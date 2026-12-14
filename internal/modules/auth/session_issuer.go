package auth

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/Pawstad/daymark-engine/internal/platform/clock"
	apperrors "github.com/Pawstad/daymark-engine/internal/shared/errors"
)

// sessionIssuer manages opaque token generation, hybrid Web/Mobile session creation,
// atomic mobile refresh rotation, and session-family revocation on reuse detection.
type sessionIssuer struct {
	repo     AuthRepository
	csrf     *CSRFSigner
	sessions *sessionCacheStore
	clk      clock.Clock
	log      *slog.Logger
	cfg      ServiceConfig
}

func (i *sessionIssuer) Issue(
	ctx context.Context,
	user *AuthbossUser,
	clientType ClientType,
	familyID uuid.UUID,
	userAgent, ipAddress string,
) (*AuthResult, error) {
	now := i.clk.Now().UTC()
	sessionID := uuid.New()

	accessRaw, accessHash, err := GenerateOpaqueToken()
	if err != nil {
		return nil, apperrors.Internal(err)
	}

	var (
		refreshRaw       string
		refreshHash      string
		csrfToken        string
		accessTTL        time.Duration
		refreshExpiresAt time.Time
	)

	switch clientType {
	case ClientTypeWeb:
		accessTTL = i.cfg.WebSessionTTL
		if i.csrf == nil {
			return nil, apperrors.Internal(errors.New("csrf signer not configured"))
		}
		csrfToken, err = i.csrf.Sign(sessionID)
		if err != nil {
			return nil, apperrors.Internal(err)
		}
	case ClientTypeMobile:
		accessTTL = i.cfg.AccessTokenTTL
		refreshRaw, refreshHash, err = GenerateOpaqueToken()
		if err != nil {
			return nil, apperrors.Internal(err)
		}
		refreshExpiresAt = now.Add(i.cfg.RefreshTokenTTL)
	default:
		return nil, ErrInvalidClientType
	}

	created, err := i.repo.CreateSession(ctx, CreateSessionParams{
		ID:               sessionID,
		UserID:           user.ID,
		FamilyID:         familyID,
		ClientType:       clientType,
		AccessTokenHash:  accessHash,
		RefreshTokenHash: refreshHash,
		UserAgent:        userAgent,
		IPAddress:        ipAddress,
		ExpiresAt:        now.Add(accessTTL),
		RefreshExpiresAt: refreshExpiresAt,
		CreatedAt:        now,
	})
	if err != nil {
		return nil, apperrors.Internal(err)
	}

	i.sessions.Set(ctx, accessHash, toVerifiedSession(created), now)
	return buildAuthResult(user, created, accessRaw, refreshRaw, csrfToken, accessTTL), nil
}

func (i *sessionIssuer) Rotate(
	ctx context.Context,
	oldSess *Session,
	user *AuthbossUser,
	userAgent, ipAddress string,
	now time.Time,
) (*AuthResult, error) {
	newAccessRaw, newAccessHash, err := GenerateOpaqueToken()
	if err != nil {
		return nil, apperrors.Internal(err)
	}
	newRefreshRaw, newRefreshHash, err := GenerateOpaqueToken()
	if err != nil {
		return nil, apperrors.Internal(err)
	}

	newSess, err := i.repo.RotateSession(ctx, RotateSessionParams{
		OldSessionID: oldSess.ID,
		RotatedAt:    now,
		NewSession: CreateSessionParams{
			ID:               uuid.New(),
			UserID:           user.ID,
			FamilyID:         oldSess.FamilyID,
			ClientType:       ClientTypeMobile,
			AccessTokenHash:  newAccessHash,
			RefreshTokenHash: newRefreshHash,
			UserAgent:        userAgent,
			IPAddress:        ipAddress,
			ExpiresAt:        now.Add(i.cfg.AccessTokenTTL),
			RefreshExpiresAt: now.Add(i.cfg.RefreshTokenTTL),
			CreatedAt:        now,
		},
	})
	if err != nil {
		if errors.Is(err, ErrSessionAlreadyRotated) {
			i.RevokeFamilyOnReuse(ctx, oldSess, now)
			return nil, apperrors.Unauthorized(InvalidRefreshTokenMessage)
		}
		return nil, apperrors.Internal(err)
	}

	i.sessions.Evict(ctx, oldSess.AccessTokenHash)
	i.sessions.Set(ctx, newAccessHash, toVerifiedSession(newSess), now)
	return buildAuthResult(user, newSess, newAccessRaw, newRefreshRaw, "", i.cfg.AccessTokenTTL), nil
}

func (i *sessionIssuer) RevokeFamilyOnReuse(ctx context.Context, sess *Session, now time.Time) {
	revokedHashes, err := i.repo.RevokeSessionFamily(ctx, sess.FamilyID, now)
	if err != nil {
		i.log.ErrorContext(ctx, "auth.refresh_reuse_revoke_failed",
			slog.String("user_id", sess.UserID.String()),
			slog.String("family_id", sess.FamilyID.String()),
			slog.String("error", err.Error()),
		)
		return
	}
	i.sessions.Evict(ctx, revokedHashes...)
	i.log.WarnContext(ctx, "auth.refresh_reuse_detected",
		slog.String("user_id", sess.UserID.String()),
		slog.String("family_id", sess.FamilyID.String()),
		slog.Int("revoked_count", len(revokedHashes)),
	)
}

func toVerifiedSession(s *Session) VerifiedSession {
	return VerifiedSession{
		SessionID:  s.ID,
		UserID:     s.UserID,
		FamilyID:   s.FamilyID,
		ClientType: s.ClientType,
		ExpiresAt:  s.ExpiresAt,
	}
}

func buildAuthResult(
	user *AuthbossUser,
	sess *Session,
	accessRaw, refreshRaw, csrfToken string,
	ttl time.Duration,
) *AuthResult {
	return &AuthResult{
		User:         user,
		SessionID:    sess.ID,
		ClientType:   sess.ClientType,
		AccessToken:  accessRaw,
		RefreshToken: refreshRaw,
		CSRFToken:    csrfToken,
		ExpiresAt:    sess.ExpiresAt,
		ExpiresIn:    int64(ttl.Seconds()),
	}
}
