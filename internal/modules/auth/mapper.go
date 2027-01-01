package auth

func toAuthResponse(res *AuthResult) AuthResponse {
	out := AuthResponse{
		User: AuthUserSummary{
			ID:            res.User.ID,
			Email:         res.User.Email,
			EmailVerified: res.User.Confirmed,
		},
		SessionID:  res.SessionID,
		ClientType: res.ClientType,
		ExpiresIn:  res.ExpiresIn,
	}

	switch res.ClientType {
	case ClientTypeWeb:
		out.CSRFToken = res.CSRFToken
	case ClientTypeMobile:
		out.AccessToken = res.AccessToken
		out.RefreshToken = res.RefreshToken
	}
	return out
}

func toSessionItemResponses(items []SessionSummary) []SessionItemResponse {
	out := make([]SessionItemResponse, 0, len(items))
	for _, s := range items {
		out = append(out, SessionItemResponse{
			ID:         s.ID,
			ClientType: s.ClientType,
			UserAgent:  s.UserAgent,
			CreatedAt:  s.CreatedAt,
			ExpiresAt:  s.ExpiresAt,
			IsCurrent:  s.IsCurrent,
		})
	}
	return out
}
