package validation

import (
	"bytes"
	"encoding/json"
	"io"

	apperrors "github.com/Pawstad/daymark-engine/internal/shared/errors"
)

// DefaultMaxJSONBodyBytes caps inbound JSON payloads at 1 MiB to prevent memory exhaustion.
const DefaultMaxJSONBodyBytes int64 = 1 << 20

// DecodeStrictJSON decodes a single bounded JSON object into dst, rejecting nil/empty/non-object
// bodies, oversized payloads, unknown fields, and trailing tokens/garbage.
func DecodeStrictJSON(r io.Reader, dst any, maxBytes int64) error {
	if r == nil {
		return apperrors.Validation("invalid request body", nil)
	}
	if maxBytes <= 0 {
		maxBytes = DefaultMaxJSONBodyBytes
	}

	raw, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if err != nil {
		return apperrors.Validation("invalid request body", nil)
	}
	if int64(len(raw)) > maxBytes {
		return apperrors.Validation("request body exceeds maximum allowed size", nil)
	}

	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return apperrors.Validation("invalid request body", nil)
	}

	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return apperrors.Validation("invalid request body", nil)
	}

	var trailing struct{}
	if err := dec.Decode(&trailing); err != io.EOF {
		return apperrors.Validation("invalid request body", nil)
	}
	return nil
}
