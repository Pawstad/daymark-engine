package user

func toProfileResponse(p *Profile) ProfileResponse {
	return ProfileResponse{
		ID:            p.UserID,
		Email:         p.Email,
		EmailVerified: p.EmailVerified,
		DisplayName:   p.DisplayName,
		Timezone:      p.Timezone,
		CreatedAt:     p.CreatedAt,
	}
}
