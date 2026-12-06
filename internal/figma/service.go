package figma

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/lucsky/cuid"

	"my-go-app/internal/models"
)

const Provider = "figma"

// containerTypes are the node types that can be imported as a design root.
var containerTypes = map[string]bool{
	"FRAME": true, "COMPONENT": true, "COMPONENT_SET": true, "INSTANCE": true, "GROUP": true, "SECTION": true,
}

var (
	fileKeyPattern = regexp.MustCompile(`^[A-Za-z0-9]{10,128}$`)
	nodeIDPattern  = regexp.MustCompile(`^I?\d+:\d+(;\d+:\d+)*$`)
)

type Store interface {
	Get(ctx context.Context, userID, provider string) (*models.UserIntegration, error)
	Upsert(ctx context.Context, in *models.UserIntegration) error
	Delete(ctx context.Context, userID, provider string) error
}

type API interface {
	Me(ctx context.Context, token string) (Me, error)
	Nodes(ctx context.Context, token, fileKey, nodeID string) (json.RawMessage, error)
	ImageFills(ctx context.Context, token, fileKey string) (map[string]string, error)
	RenderPNG(ctx context.Context, token, fileKey string, ids []string) (map[string]string, error)
}

type ImageUploader interface {
	UploadBytes(ctx context.Context, userID string, imageName *string, data []byte) (*models.ImageUploadResponse, error)
}

type Limits struct {
	MaxNodes      int
	MaxAssets     int
	Concurrency   int
	ImportTimeout time.Duration
}

var DefaultLimits = Limits{MaxNodes: 2000, MaxAssets: 60, Concurrency: 4, ImportTimeout: 60 * time.Second}

type Status struct {
	// Available is false when INTEGRATION_ENCRYPTION_KEY is missing; the
	// editor hides the feature instead of offering a Connect that would 503.
	Available     bool   `json:"available"`
	Connected     bool   `json:"connected"`
	AccountHandle string `json:"accountHandle,omitempty"`
}

type ImportResult struct {
	Document json.RawMessage   `json:"document"`
	Assets   map[string]string `json:"assets"`
	Warnings []string          `json:"warnings"`
}

type Service struct {
	store    Store
	box      *SecretBox // nil when INTEGRATION_ENCRYPTION_KEY is missing
	api      API
	images   ImageUploader
	download Downloader
	limits   Limits
	now      func() time.Time
}

func NewService(store Store, box *SecretBox, api API, images ImageUploader, download Downloader) *Service {
	return &Service{store: store, box: box, api: api, images: images, download: download, limits: DefaultLimits, now: time.Now}
}

func (s *Service) Status(ctx context.Context, userID string) (Status, error) {
	if s.box == nil {
		return Status{}, nil
	}
	row, err := s.store.Get(ctx, userID, Provider)
	if err != nil {
		return Status{}, err
	}
	if row == nil {
		return Status{Available: true}, nil
	}
	st := Status{Available: true, Connected: true}
	if row.AccountHandle != nil {
		st.AccountHandle = *row.AccountHandle
	}
	return st, nil
}

func (s *Service) Connect(ctx context.Context, userID, token string) (Status, error) {
	if s.box == nil {
		return Status{}, ErrUnavailable
	}
	token = strings.TrimSpace(token)
	if token == "" || len(token) > 256 {
		return Status{}, ErrTokenInvalid
	}
	me, err := s.api.Me(ctx, token)
	if err != nil {
		return Status{}, err
	}
	sealed, err := s.box.Seal([]byte(token), []byte(userID))
	if err != nil {
		return Status{}, err
	}
	handle := me.Handle
	if handle == "" {
		handle = me.Email
	}
	now := s.now()
	row := &models.UserIntegration{
		Id: cuid.New(), UserId: userID, Provider: Provider, SecretCipher: sealed,
		AccountHandle: &handle, CreatedAt: now, UpdatedAt: now,
	}
	if err := s.store.Upsert(ctx, row); err != nil {
		return Status{}, err
	}
	return Status{Available: true, Connected: true, AccountHandle: handle}, nil
}

func (s *Service) Disconnect(ctx context.Context, userID string) error {
	return s.store.Delete(ctx, userID, Provider)
}

func (s *Service) Import(ctx context.Context, userID, fileKey, nodeID string) (*ImportResult, error) {
	if !fileKeyPattern.MatchString(fileKey) || !nodeIDPattern.MatchString(nodeID) {
		return nil, ErrBadRequest
	}
	if s.box == nil {
		return nil, ErrUnavailable
	}
	token, err := s.token(ctx, userID)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, s.limits.ImportTimeout)
	defer cancel()

	doc, err := s.api.Nodes(ctx, token, fileKey, nodeID)
	if err != nil {
		return nil, s.classify(ctx, token, err)
	}
	var root Node
	if err := json.Unmarshal(doc, &root); err != nil {
		return nil, fmt.Errorf("decode figma document: %w", err)
	}
	if !containerTypes[root.Type] {
		return nil, ErrBadRequest
	}
	walk := Walk(root)
	if walk.NodeCount > s.limits.MaxNodes {
		return nil, ErrTooLarge
	}
	expected := len(walk.ImageRefs) + len(walk.VectorIDs)
	if expected > s.limits.MaxAssets {
		return nil, ErrTooManyAssets
	}

	sources := map[string]string{}
	if len(walk.ImageRefs) > 0 {
		fills, err := s.api.ImageFills(ctx, token, fileKey)
		if err != nil {
			if fatal := s.fatalAssetError(ctx, token, err, "image fills"); fatal != nil {
				return nil, fatal
			}
		}
		for _, ref := range walk.ImageRefs {
			if u := fills[ref]; u != "" {
				sources["image:"+ref] = u
			}
		}
	}
	if len(walk.VectorIDs) > 0 {
		renders, err := s.api.RenderPNG(ctx, token, fileKey, walk.VectorIDs)
		if err != nil {
			if fatal := s.fatalAssetError(ctx, token, err, "vector renders"); fatal != nil {
				return nil, fatal
			}
		}
		for _, id := range walk.VectorIDs {
			if u := renders[id]; u != "" {
				sources["vector:"+id] = u
			}
		}
	}

	assets := s.rehost(ctx, userID, sources)
	warnings := []string{}
	if missing := expected - len(assets); missing > 0 {
		noun := "images"
		if missing == 1 {
			noun = "image"
		}
		warnings = append(warnings, fmt.Sprintf("%d %s could not be imported", missing, noun))
	}
	return &ImportResult{Document: doc, Assets: assets, Warnings: warnings}, nil
}

func (s *Service) token(ctx context.Context, userID string) (string, error) {
	row, err := s.store.Get(ctx, userID, Provider)
	if err != nil {
		return "", err
	}
	if row == nil {
		return "", ErrNotConnected
	}
	plain, err := s.box.Open(row.SecretCipher, []byte(userID))
	if err != nil {
		// The key changed or the row is corrupt: the user has to reconnect.
		return "", ErrTokenInvalid
	}
	return string(plain), nil
}

// fatalAssetError returns the error that must abort the import, or nil when
// the failure only costs some images (they surface via the warning count).
func (s *Service) fatalAssetError(ctx context.Context, token string, err error, what string) error {
	err = s.classify(ctx, token, err)
	if errors.Is(err, ErrTokenInvalid) || errors.Is(err, ErrNoAccess) || errors.Is(err, ErrRateLimited) ||
		errors.Is(err, ErrTimeout) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	slog.Warn("figma asset lookup failed; continuing without it", slog.String("step", what), slog.String("error", err.Error()))
	return nil
}

// classify turns Figma's ambiguous 403 into token-invalid or no-access.
func (s *Service) classify(ctx context.Context, token string, err error) error {
	if !errors.Is(err, ErrForbidden) {
		return err
	}
	if _, meErr := s.api.Me(ctx, token); meErr != nil {
		if errors.Is(meErr, ErrTokenInvalid) {
			return ErrTokenInvalid
		}
		return meErr
	}
	return ErrNoAccess
}

var assetNameReplacer = strings.NewReplacer(":", "-", ";", "-")

func (s *Service) rehost(ctx context.Context, userID string, sources map[string]string) map[string]string {
	out := make(map[string]string, len(sources))
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, s.limits.Concurrency)
	for key, src := range sources {
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-sem }()
			data, err := s.download(ctx, src)
			if err != nil {
				slog.Warn("figma asset download failed", slog.String("asset", key), slog.String("error", err.Error()))
				return
			}
			name := "figma-" + assetNameReplacer.Replace(key)
			resp, err := s.images.UploadBytes(ctx, userID, &name, data)
			if err != nil {
				slog.Warn("figma asset upload failed", slog.String("asset", key), slog.String("error", err.Error()))
				return
			}
			mu.Lock()
			out[key] = resp.ImageLink
			mu.Unlock()
		}()
	}
	wg.Wait()
	return out
}
