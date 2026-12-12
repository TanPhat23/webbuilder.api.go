package email

import (
	"fmt"
	"html"
	"os"
	"strings"

	"github.com/sendgrid/sendgrid-go"
	"github.com/sendgrid/sendgrid-go/helpers/mail"
	"gopkg.in/gomail.v2"
)

// EmailService sends transactional emails via SendGrid or SMTP.
type EmailService struct {
	dialer      *gomail.Dialer
	from        string
	sendgrid    *sendgrid.Client
	useSendgrid bool
}

// NewEmailService constructs an EmailService configured from environment variables.
func NewEmailService() *EmailService {
	sendgridKey := os.Getenv("SENDGRID_API_KEY")
	from := os.Getenv("SMTP_FROM")
	if from == "" {
		from = "noreply@webbuilder.com" // default
	}

	if sendgridKey != "" {
		client := sendgrid.NewSendClient(sendgridKey)
		fmt.Println("Email service initialized with SendGrid")
		return &EmailService{
			from:        from,
			sendgrid:    client,
			useSendgrid: true,
		}
	}

	// Fall back to SMTP
	host := os.Getenv("SMTP_HOST")
	portStr := os.Getenv("SMTP_PORT")
	user := os.Getenv("SMTP_USER")
	pass := os.Getenv("SMTP_PASS")

	if host == "" || portStr == "" || user == "" || pass == "" {
		fmt.Println("Neither SendGrid nor SMTP configuration complete, emails will not be sent")
		return &EmailService{from: from}
	}

	port := 587 // default
	if portStr != "" {
		fmt.Sscanf(portStr, "%d", &port)
	}

	dialer := gomail.NewDialer(host, port, user, pass)
	fmt.Println("Email service initialized with SMTP")

	return &EmailService{
		dialer: dialer,
		from:   from,
	}
}

// IsConfigured reports whether SendGrid or SMTP transport is configured.
func (e *EmailService) IsConfigured() bool {
	if e == nil {
		return false
	}
	return (e.useSendgrid && e.sendgrid != nil) || e.dialer != nil
}

// SendSiteConfirmationEmail sends a white-labeled email confirmation link to a site visitor.
// It uses the site's own name as the sender display name and never exposes platform branding.
func (e *EmailService) SendSiteConfirmationEmail(to, siteName, confirmLink string) error {
	brand := strings.TrimSpace(siteName)
	if brand == "" {
		brand = "Account Verification"
	}
	subject := fmt.Sprintf("Confirm your email for %s", brand)
	safeBrand := html.EscapeString(brand)
	safeLink := html.EscapeString(confirmLink)
	htmlContent := fmt.Sprintf(`<!doctype html>
<html lang="en">
<body style="margin:0;padding:24px;background-color:#f4f4f5;font-family:-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,sans-serif;color:#18181b;">
  <table role="presentation" width="100%%" cellspacing="0" cellpadding="0" style="max-width:520px;margin:0 auto;background:#ffffff;border-radius:12px;border:1px solid #e4e4e7;overflow:hidden;">
    <tr>
      <td style="padding:32px 28px;">
        <h1 style="margin:0 0 12px;font-size:20px;font-weight:600;color:#09090b;">Confirm your email address</h1>
        <p style="margin:0 0 20px;font-size:14px;line-height:1.6;color:#3f3f46;">
          Thanks for signing up for <strong>%s</strong>. Please confirm your email address by clicking the button below.
        </p>
        <p style="margin:0 0 24px;">
          <a href="%s" style="display:inline-block;background-color:#18181b;color:#ffffff;font-size:14px;font-weight:500;text-decoration:none;padding:10px 20px;border-radius:8px;">Confirm email address</a>
        </p>
        <p style="margin:0 0 8px;font-size:12px;line-height:1.5;color:#71717a;">
          This link will expire in 24 hours. If you did not create an account on %s, you can safely ignore this email.
        </p>
      </td>
    </tr>
  </table>
</body>
</html>`, safeBrand, safeLink, safeBrand)

	if e.useSendgrid && e.sendgrid != nil {
		from := mail.NewEmail(brand, e.from)
		toEmail := mail.NewEmail("", to)
		message := mail.NewSingleEmail(from, subject, toEmail, "", htmlContent)
		response, err := e.sendgrid.Send(message)
		if err != nil {
			return err
		}
		if response.StatusCode >= 400 {
			return fmt.Errorf("email provider error: %d", response.StatusCode)
		}
		return nil
	}
	if e.dialer != nil {
		m := gomail.NewMessage()
		m.SetAddressHeader("From", e.from, brand)
		m.SetHeader("To", to)
		m.SetHeader("Subject", subject)
		m.SetBody("text/html", htmlContent)
		return e.dialer.DialAndSend(m)
	}
	fmt.Printf("Mock site confirmation email to %s for %s: %s\n", to, brand, confirmLink)
	return nil
}

// SendInvitationEmail sends a project collaborator invitation email.
func (e *EmailService) SendInvitationEmail(to, projectName, inviteLink string) error {
	fmt.Printf("Attempting to send invitation email to %s for project %s\n", to, projectName)
	if e.useSendgrid && e.sendgrid != nil {
		return e.sendInvitationEmailSendGrid(to, projectName, inviteLink)
	} else if e.dialer != nil {
		return e.sendInvitationEmailSMTP(to, projectName, inviteLink)
	} else {
		fmt.Printf("Mock email: Invitation to %s for project %s: %s\n", to, projectName, inviteLink)
		return nil
	}
}

func (e *EmailService) sendInvitationEmailSendGrid(to, projectName, inviteLink string) error {
	from := mail.NewEmail("WebBuilder", e.from)
	subject := fmt.Sprintf("Invitation to collaborate on %s", projectName)
	toEmail := mail.NewEmail("", to)

	htmlContent := fmt.Sprintf(`
<html>
<body>
<h2>You've been invited to collaborate!</h2>
<p>You have been invited to join the project <strong>%s</strong> as a collaborator.</p>
<p>Click the link below to accept the invitation:</p>
<a href="%s" style="background-color: #007bff; color: white; padding: 10px 20px; text-decoration: none; border-radius: 5px;">Accept Invitation</a>
<p>This link will expire in 7 days.</p>
<p>If you did not expect this invitation, please ignore this email.</p>
</body>
</html>
`, projectName, inviteLink)

	message := mail.NewSingleEmail(from, subject, toEmail, "", htmlContent)

	fmt.Printf("Sending invitation email via SendGrid to %s\n", to)
	response, err := e.sendgrid.Send(message)
	if err != nil {
		fmt.Printf("Failed to send email via SendGrid: %v\n", err)
		return err
	}

	if response.StatusCode >= 400 {
		err := fmt.Errorf("SendGrid error: %d - %s", response.StatusCode, response.Body)
		fmt.Printf("Failed to send email via SendGrid: %v\n", err)
		return err
	}

	fmt.Printf("Successfully sent invitation email via SendGrid to %s\n", to)
	return nil
}

func (e *EmailService) sendInvitationEmailSMTP(to, projectName, inviteLink string) error {
	m := gomail.NewMessage()
	m.SetHeader("From", e.from)
	m.SetHeader("To", to)
	m.SetHeader("Subject", fmt.Sprintf("Invitation to collaborate on %s", projectName))
	m.SetBody("text/html", fmt.Sprintf(`
<html>
<body>
<h2>You've been invited to collaborate!</h2>
<p>You have been invited to join the project <strong>%s</strong> as a collaborator.</p>
<p>Click the link below to accept the invitation:</p>
<a href="%s" style="background-color: #007bff; color: white; padding: 10px 20px; text-decoration: none; border-radius: 5px;">Accept Invitation</a>
<p>This link will expire in 7 days.</p>
<p>If you did not expect this invitation, please ignore this email.</p>
</body>
</html>
`, projectName, inviteLink))

	fmt.Printf("Sending invitation email via SMTP to %s\n", to)
	err := e.dialer.DialAndSend(m)
	if err != nil {
		fmt.Printf("Failed to send email via SMTP: %v\n", err)
		return err
	}
	fmt.Printf("Successfully sent invitation email via SMTP to %s\n", to)
	return nil
}
