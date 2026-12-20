package supabaseint

import (
	"context"
	"fmt"
	"html"
	"strconv"
	"strings"
)

func whiteLabelEmailTemplate(brand, heading, bodyCopy, ctaLabel string) string {
	safeBrand := html.EscapeString(brand)
	return fmt.Sprintf(`<!doctype html>
<html lang="en">
<body style="margin:0;padding:24px;background-color:#f4f4f5;font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,sans-serif;color:#18181b;">
  <table role="presentation" width="100%%" cellspacing="0" cellpadding="0" style="max-width:520px;margin:0 auto;background:#ffffff;border-radius:12px;border:1px solid #e4e4e7;overflow:hidden;">
    <tr>
      <td style="padding:32px 28px;">
        <h1 style="margin:0 0 12px;font-size:20px;font-weight:600;color:#09090b;">%s</h1>
        <p style="margin:0 0 20px;font-size:14px;line-height:1.6;color:#3f3f46;">%s</p>
        <p style="margin:0 0 24px;">
          <a href="{{ .ConfirmationURL }}" style="display:inline-block;background-color:#18181b;color:#ffffff;font-size:14px;font-weight:500;text-decoration:none;padding:10px 20px;border-radius:8px;">%s</a>
        </p>
        <p style="margin:0;font-size:12px;line-height:1.5;color:#71717a;">
          If you did not request this email from %s, you can safely ignore it.
        </p>
      </td>
    </tr>
  </table>
</body>
</html>`, heading, bodyCopy, ctaLabel, safeBrand)
}

func validateAndBuildSMTPPatch(in UpdateEmailBrandingInput, smtpSenderName string) (map[string]any, error) {
	smtpHost := strings.TrimSpace(in.SMTPHost)
	if smtpHost == "" {
		return nil, nil
	}
	if len(smtpHost) > 255 || strings.ContainsAny(smtpHost, " \t\r\n") {
		return nil, &CodedError{
			Status: 400,
			Code:   "invalid_smtp_host",
			Detail: "SMTP host must be a valid hostname.",
		}
	}
	smtpPort := strings.TrimSpace(in.SMTPPort)
	if smtpPort == "" {
		smtpPort = "587"
	}
	portNum, convErr := strconv.Atoi(smtpPort)
	if convErr != nil || portNum < 1 || portNum > 65535 {
		return nil, &CodedError{
			Status: 400,
			Code:   "invalid_smtp_port",
			Detail: "SMTP port must be a number between 1 and 65535.",
		}
	}
	smtpAdminEmail := strings.TrimSpace(in.SMTPAdminEmail)
	if smtpAdminEmail == "" || !strings.Contains(smtpAdminEmail, "@") || len(smtpAdminEmail) > 320 {
		return nil, &CodedError{
			Status: 400,
			Code:   "invalid_smtp_admin_email",
			Detail: "Sender email address is required when configuring custom SMTP.",
		}
	}
	patch := map[string]any{
		"smtp_host":        smtpHost,
		"smtp_port":        strconv.Itoa(portNum),
		"smtp_user":        strings.TrimSpace(in.SMTPUser),
		"smtp_admin_email": smtpAdminEmail,
	}
	if smtpSenderName != "" {
		patch["smtp_sender_name"] = smtpSenderName
	}
	if in.SMTPPass != "" {
		patch["smtp_pass"] = in.SMTPPass
	}
	return patch, nil
}

func buildWhiteLabelEmailTemplates(brand, confirmationSubject string) map[string]any {
	if brand == "" {
		brand = "your account"
	}
	confirmSubject := strings.TrimSpace(confirmationSubject)
	if confirmSubject == "" {
		confirmSubject = fmt.Sprintf("Confirm your email for %s", brand)
	}
	safeBrand := html.EscapeString(brand)
	return map[string]any{
		"mailer_subjects_confirmation": confirmSubject,
		"mailer_templates_confirmation_content": whiteLabelEmailTemplate(
			brand,
			"Confirm your email address",
			fmt.Sprintf("Thanks for signing up for <strong>%s</strong>. Click the button below to confirm your email address.", safeBrand),
			"Confirm email address",
		),
		"mailer_subjects_recovery": fmt.Sprintf("Reset your password for %s", brand),
		"mailer_templates_recovery_content": whiteLabelEmailTemplate(
			brand,
			"Reset your password",
			fmt.Sprintf("We received a request to reset your password for <strong>%s</strong>. Click the button below to choose a new password.", safeBrand),
			"Reset password",
		),
		"mailer_subjects_magic_link": fmt.Sprintf("Your sign-in link for %s", brand),
		"mailer_templates_magic_link_content": whiteLabelEmailTemplate(
			brand,
			"Sign in to "+safeBrand,
			fmt.Sprintf("Click the button below to sign in to <strong>%s</strong>.", safeBrand),
			"Sign in",
		),
	}
}

// GetEmailBranding reads the current email confirmation and custom SMTP settings from Supabase Auth.
func (s *Service) GetEmailBranding(ctx context.Context, userID, projectID, explicitRef string) (EmailBrandingConfig, error) {
	project, ref, err := s.resolveProjectAndRef(ctx, userID, projectID, explicitRef)
	if err != nil {
		return EmailBrandingConfig{}, err
	}
	accessToken, err := s.validAccessToken(ctx, userID)
	if err != nil {
		return EmailBrandingConfig{}, err
	}
	authCfg, err := s.api.GetAuthConfig(ctx, accessToken, ref)
	if err != nil {
		return EmailBrandingConfig{}, err
	}
	senderName := strings.TrimSpace(authCfg.SMTPSenderName)
	if senderName == "" && project != nil {
		senderName = strings.TrimSpace(project.Name)
	}
	subject := strings.TrimSpace(authCfg.MailerSubjectsConfirmation)
	if subject == "" && senderName != "" {
		subject = fmt.Sprintf("Confirm your email for %s", senderName)
	}
	return EmailBrandingConfig{
		ProjectRef:               ref,
		RequireEmailConfirmation: !authCfg.MailerAutoconfirm,
		CustomSMTPConfigured:     strings.TrimSpace(authCfg.SMTPHost) != "",
		SMTPHost:                 strings.TrimSpace(authCfg.SMTPHost),
		SMTPPort:                 strings.TrimSpace(authCfg.SMTPPort),
		SMTPUser:                 strings.TrimSpace(authCfg.SMTPUser),
		SMTPAdminEmail:           strings.TrimSpace(authCfg.SMTPAdminEmail),
		SMTPSenderName:           senderName,
		ConfirmationSubject:      subject,
	}, nil
}

// UpdateEmailBranding configures Supabase Auth email confirmation, custom SMTP, and white-label templates.
func (s *Service) UpdateEmailBranding(ctx context.Context, userID, projectID string, in UpdateEmailBrandingInput) (EmailBrandingConfig, error) {
	project, ref, err := s.resolveProjectAndRef(ctx, userID, projectID, in.ProjectRef)
	if err != nil {
		return EmailBrandingConfig{}, err
	}
	accessToken, err := s.validAccessToken(ctx, userID)
	if err != nil {
		return EmailBrandingConfig{}, err
	}

	basePatch := map[string]any{}
	if in.RequireEmailConfirmation != nil {
		basePatch["mailer_autoconfirm"] = !*in.RequireEmailConfirmation
	}

	smtpSenderName := strings.TrimSpace(in.SMTPSenderName)
	if smtpSenderName == "" && project != nil {
		smtpSenderName = strings.TrimSpace(project.Name)
	}
	smtpPatch, err := validateAndBuildSMTPPatch(in, smtpSenderName)
	if err != nil {
		return EmailBrandingConfig{}, err
	}
	for k, v := range smtpPatch {
		basePatch[k] = v
	}

	if len(basePatch) > 0 {
		if err := s.api.PatchAuthConfig(ctx, accessToken, ref, basePatch); err != nil {
			return EmailBrandingConfig{}, err
		}
	}

	// Supabase Free tier only allows modifying email templates/subjects once Custom SMTP is configured.
	// Check whether Custom SMTP is now configured (either just provided or already present on the project).
	hasCustomSMTP := len(smtpPatch) > 0
	if !hasCustomSMTP {
		if existing, getErr := s.api.GetAuthConfig(ctx, accessToken, ref); getErr == nil && existing != nil {
			hasCustomSMTP = strings.TrimSpace(existing.SMTPHost) != ""
		}
	}

	applyTemplates := true
	if in.ApplyWhiteLabelTemplates != nil {
		applyTemplates = *in.ApplyWhiteLabelTemplates
	}
	if hasCustomSMTP && applyTemplates {
		templatePatch := buildWhiteLabelEmailTemplates(smtpSenderName, in.ConfirmationSubject)
		if err := s.api.PatchAuthConfig(ctx, accessToken, ref, templatePatch); err != nil {
			return EmailBrandingConfig{}, err
		}
	}

	return s.GetEmailBranding(ctx, userID, projectID, ref)
}
