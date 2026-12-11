package projects

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"

	"my-go-app/internal/models"
)

func generateDomainVerifyToken() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "wb-verify=" + hex.EncodeToString(b[:]), nil
}

func (s *ProjectService) GetPublicByDomain(ctx context.Context, domain string) (*models.Project, error) {
	if strings.TrimSpace(domain) == "" {
		return nil, errors.New("domain is required")
	}
	return s.projectRepo.GetPublicByDomain(ctx, domain)
}

func (s *ProjectService) Publish(ctx context.Context, projectID, userID, note string) (*models.PublishSnapshot, *models.Project, error) {
	if projectID == "" || userID == "" {
		return nil, nil, errors.New("projectId and userId are required")
	}
	if _, err := s.projectRepo.GetWithAccess(ctx, projectID, userID); err != nil {
		return nil, nil, err
	}
	return s.projectRepo.CreatePublishSnapshot(ctx, projectID, userID, strings.TrimSpace(note))
}

func (s *ProjectService) Unpublish(ctx context.Context, projectID, userID string) (*models.Project, error) {
	if projectID == "" || userID == "" {
		return nil, errors.New("projectId and userId are required")
	}
	if _, err := s.projectRepo.GetWithAccess(ctx, projectID, userID); err != nil {
		return nil, err
	}
	return s.projectRepo.Unpublish(ctx, projectID)
}

func (s *ProjectService) ListPublishSnapshots(ctx context.Context, projectID, userID string) ([]models.PublishSnapshotSummary, error) {
	if projectID == "" || userID == "" {
		return nil, errors.New("projectId and userId are required")
	}
	if _, err := s.projectRepo.GetWithAccess(ctx, projectID, userID); err != nil {
		return nil, err
	}
	return s.projectRepo.ListPublishSnapshots(ctx, projectID)
}

func (s *ProjectService) RollbackPublishSnapshot(ctx context.Context, projectID, userID, snapshotID string) (*models.Project, error) {
	if projectID == "" || userID == "" || snapshotID == "" {
		return nil, errors.New("projectId, userId, and snapshotId are required")
	}
	if _, err := s.projectRepo.GetWithAccess(ctx, projectID, userID); err != nil {
		return nil, err
	}
	return s.projectRepo.RollbackPublishSnapshot(ctx, projectID, snapshotID)
}

func (s *ProjectService) UpdateDomain(ctx context.Context, projectID, userID, rawDomain string) (*models.Project, error) {
	if projectID == "" || userID == "" {
		return nil, errors.New("projectId and userId are required")
	}
	if _, err := s.projectRepo.GetWithAccess(ctx, projectID, userID); err != nil {
		return nil, err
	}
	normalized, hasValue, err := models.NormalizeCustomDomain(rawDomain)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidCustomDomain, err)
	}
	if !hasValue {
		return s.projectRepo.UpdateCustomDomain(ctx, projectID, nil, nil)
	}
	token, err := generateDomainVerifyToken()
	if err != nil {
		return nil, fmt.Errorf("failed to generate domain token: %w", err)
	}
	return s.projectRepo.UpdateCustomDomain(ctx, projectID, &normalized, &token)
}

func (s *ProjectService) VerifyDomain(ctx context.Context, projectID, userID string) (*models.Project, error) {
	if projectID == "" || userID == "" {
		return nil, errors.New("projectId and userId are required")
	}
	project, err := s.projectRepo.GetWithAccess(ctx, projectID, userID)
	if err != nil {
		return nil, err
	}
	if project.CustomDomain == nil || strings.TrimSpace(*project.CustomDomain) == "" {
		return nil, ErrDomainNotConfigured
	}
	domain := *project.CustomDomain
	if project.CustomDomainVerified {
		return project, nil
	}

	verified := false
	if project.CustomDomainToken != nil && *project.CustomDomainToken != "" {
		if txts, err := net.DefaultResolver.LookupTXT(ctx, "_webbuilder."+domain); err == nil {
			for _, txt := range txts {
				if strings.TrimSpace(txt) == *project.CustomDomainToken {
					verified = true
					break
				}
			}
		}
	}
	if !verified {
		if target := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(os.Getenv("SITES_CNAME_TARGET"))), "."); target != "" {
			if cname, err := net.DefaultResolver.LookupCNAME(ctx, domain); err == nil {
				if strings.TrimSuffix(strings.ToLower(cname), ".") == target {
					verified = true
				}
			}
		}
	}
	if !verified {
		return nil, ErrDomainVerificationFailed
	}
	return s.projectRepo.MarkCustomDomainVerified(ctx, projectID)
}
