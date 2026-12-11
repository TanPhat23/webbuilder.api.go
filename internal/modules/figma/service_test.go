package figma

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"my-go-app/internal/models"
	"my-go-app/internal/platform/security"
)

type fakeStore struct{ row *models.UserIntegration }

func (s *fakeStore) Get(_ context.Context, userID, provider string) (*models.UserIntegration, error) {
	if s.row != nil && s.row.UserId == userID && s.row.Provider == provider {
		return s.row, nil
	}
	return nil, nil
}
func (s *fakeStore) Upsert(_ context.Context, in *models.UserIntegration) error {
	cp := *in
	s.row = &cp
	return nil
}
func (s *fakeStore) Delete(context.Context, string, string) error { s.row = nil; return nil }

type fakeAPI struct {
	meErr     error
	nodes     json.RawMessage
	nodesErr  error
	fills     map[string]string
	renders   map[string]string
	fillsErr  error
	renderErr error
}

func (a *fakeAPI) Me(context.Context, string) (Me, error) {
	return Me{Handle: "ada"}, a.meErr
}
func (a *fakeAPI) Nodes(context.Context, string, string, string) (json.RawMessage, error) {
	return a.nodes, a.nodesErr
}
func (a *fakeAPI) ImageFills(context.Context, string, string) (map[string]string, error) {
	return a.fills, a.fillsErr
}
func (a *fakeAPI) RenderPNG(_ context.Context, _, _ string, ids []string) (map[string]string, error) {
	if a.renderErr != nil {
		return nil, a.renderErr
	}
	out := map[string]string{}
	for _, id := range ids {
		if u, ok := a.renders[id]; ok {
			out[id] = u
		}
	}
	return out, nil
}

type fakeUploader struct {
	mu    sync.Mutex
	names []string
}

func (u *fakeUploader) UploadBytes(_ context.Context, _ string, name *string, data []byte) (*models.ImageUploadResponse, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.names = append(u.names, *name)
	return &models.ImageUploadResponse{ImageId: "img", ImageLink: "https://cdn.test/" + string(data)}, nil
}

func fakeDownload(_ context.Context, src string) ([]byte, error) {
	if strings.Contains(src, "broken") {
		return nil, errors.New("boom")
	}
	return []byte(path.Base(src)), nil
}

func newTestService(t *testing.T, api *fakeAPI, store *fakeStore) *Service {
	t.Helper()
	box, err := security.NewSecretBox(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	s := NewService(store, box, api, &fakeUploader{}, fakeDownload)
	s.now = func() time.Time { return time.Unix(0, 0) }
	return s
}

func connected(t *testing.T, s *Service) {
	t.Helper()
	if _, err := s.Connect(context.Background(), "u1", "figd_tok"); err != nil {
		t.Fatal(err)
	}
}

func TestConnectStoresSealedTokenOnly(t *testing.T) {
	store := &fakeStore{}
	s := newTestService(t, &fakeAPI{}, store)
	st, err := s.Connect(context.Background(), "u1", "  figd_tok  ")
	if err != nil || !st.Connected || st.AccountHandle != "ada" {
		t.Fatalf("Connect = %+v, %v", st, err)
	}
	if bytes.Contains(store.row.SecretCipher, []byte("figd_tok")) {
		t.Fatal("token stored in plaintext")
	}
	if got, _ := s.Status(context.Background(), "u1"); !got.Connected || got.AccountHandle != "ada" {
		t.Fatalf("Status = %+v", got)
	}
}

func TestConnectRejectsInvalidToken(t *testing.T) {
	store := &fakeStore{}
	s := newTestService(t, &fakeAPI{meErr: ErrTokenInvalid}, store)
	if _, err := s.Connect(context.Background(), "u1", "bad"); !errors.Is(err, ErrTokenInvalid) {
		t.Fatalf("err = %v", err)
	}
	if _, err := s.Connect(context.Background(), "u1", "   "); !errors.Is(err, ErrTokenInvalid) {
		t.Fatalf("blank: err = %v", err)
	}
	if store.row != nil {
		t.Fatal("invalid token was stored")
	}
}

func TestWithoutKeyConnectAndImportAreUnavailable(t *testing.T) {
	s := NewService(&fakeStore{}, nil, &fakeAPI{}, &fakeUploader{}, fakeDownload)
	if _, err := s.Connect(context.Background(), "u1", "tok"); !errors.Is(err, ErrUnavailable) {
		t.Errorf("Connect err = %v", err)
	}
	if _, err := s.Import(context.Background(), "u1", "FILEKEY1234", "1:2"); !errors.Is(err, ErrUnavailable) {
		t.Errorf("Import err = %v", err)
	}
}

func TestImportValidatesInputAndConnection(t *testing.T) {
	s := newTestService(t, &fakeAPI{}, &fakeStore{})
	for _, tc := range []struct{ key, node string }{{"short", "1:2"}, {"FILEKEY1234", "1-2"}, {"FILEKEY1234", "x"}, {"FILE/KEY123", "1:2"}} {
		if _, err := s.Import(context.Background(), "u1", tc.key, tc.node); !errors.Is(err, ErrBadRequest) {
			t.Errorf("%q %q: err = %v", tc.key, tc.node, err)
		}
	}
	if _, err := s.Import(context.Background(), "u1", "FILEKEY1234", "I1:2;3:4"); !errors.Is(err, ErrNotConnected) {
		t.Errorf("not connected: err = %v", err)
	}
}

func TestImportForbiddenIsTokenOrAccess(t *testing.T) {
	api := &fakeAPI{nodesErr: ErrForbidden}
	s := newTestService(t, api, &fakeStore{})
	connected(t, s)

	if _, err := s.Import(context.Background(), "u1", "FILEKEY1234", "1:2"); !errors.Is(err, ErrNoAccess) {
		t.Errorf("token ok: err = %v, want no access", err)
	}
	api.meErr = ErrTokenInvalid
	if _, err := s.Import(context.Background(), "u1", "FILEKEY1234", "1:2"); !errors.Is(err, ErrTokenInvalid) {
		t.Errorf("token bad: err = %v, want token invalid", err)
	}
}

func TestImportEnforcesLimits(t *testing.T) {
	raw, _ := loadFixture(t, "icons.json")
	api := &fakeAPI{nodes: raw}
	s := newTestService(t, api, &fakeStore{})
	connected(t, s)

	s.limits.MaxNodes = 5
	if _, err := s.Import(context.Background(), "u1", "FILEKEY1234", "1:1"); !errors.Is(err, ErrTooLarge) {
		t.Errorf("nodes: err = %v", err)
	}
	s.limits.MaxNodes = 100
	s.limits.MaxAssets = 3
	if _, err := s.Import(context.Background(), "u1", "FILEKEY1234", "1:1"); !errors.Is(err, ErrTooManyAssets) {
		t.Errorf("assets: err = %v", err)
	}
}

func TestImportRehostsAssetsAndReportsFailures(t *testing.T) {
	raw, _ := loadFixture(t, "icons.json")
	api := &fakeAPI{
		nodes:   raw,
		fills:   map[string]string{"abc123": "https://s3-alpha.figma.com/fill-abc"},
		renders: map[string]string{"2:1": "https://figma.com/r/star", "2:3": "https://figma.com/r/broken", "2:7": "https://figma.com/r/dot"},
	}
	s := newTestService(t, api, &fakeStore{})
	connected(t, s)

	res, err := s.Import(context.Background(), "u1", "FILEKEY1234", "1:1")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"image:abc123": "https://cdn.test/fill-abc",
		"vector:2:1":   "https://cdn.test/star",
		"vector:2:7":   "https://cdn.test/dot",
	}
	if !reflect.DeepEqual(res.Assets, want) {
		t.Errorf("Assets = %v", res.Assets)
	}
	if !reflect.DeepEqual(res.Warnings, []string{"1 image could not be imported"}) {
		t.Errorf("Warnings = %v", res.Warnings)
	}
	if string(res.Document) != string(raw) {
		t.Error("document was modified")
	}
}

func TestDisconnect(t *testing.T) {
	store := &fakeStore{}
	s := newTestService(t, &fakeAPI{}, store)
	connected(t, s)
	if err := s.Disconnect(context.Background(), "u1"); err != nil || store.row != nil {
		t.Fatalf("Disconnect: %v, row=%v", err, store.row)
	}
}

func TestImportSurvivesNonFatalAssetErrors(t *testing.T) {
	raw, _ := loadFixture(t, "icons.json")
	for name, api := range map[string]*fakeAPI{
		"render": {nodes: raw, fills: map[string]string{"abc123": "https://s3-alpha.figma.com/fill-abc"}, renderErr: errors.New("figma /v1/images: unexpected status 400")},
		"fills":  {nodes: raw, fillsErr: errors.New("figma: unexpected status 500"), renders: map[string]string{"2:1": "https://figma.com/r/star"}},
	} {
		s := newTestService(t, api, &fakeStore{})
		connected(t, s)
		res, err := s.Import(context.Background(), "u1", "FILEKEY1234", "1:1")
		if err != nil {
			t.Fatalf("%s: err = %v, want success with warning", name, err)
		}
		if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "could not be imported") {
			t.Errorf("%s: Warnings = %v", name, res.Warnings)
		}
		if len(res.Assets) == 0 {
			t.Errorf("%s: successful asset calls were discarded", name)
		}
	}
}

func TestImportStillFailsOnFatalAssetErrors(t *testing.T) {
	raw, _ := loadFixture(t, "icons.json")
	for _, fatal := range []error{ErrTokenInvalid, ErrRateLimited, ErrTimeout, ErrNoAccess} {
		for _, api := range []*fakeAPI{
			{nodes: raw, renderErr: fatal, fills: map[string]string{}},
			{nodes: raw, fillsErr: fatal},
		} {
			s := newTestService(t, api, &fakeStore{})
			connected(t, s)
			if _, err := s.Import(context.Background(), "u1", "FILEKEY1234", "1:1"); !errors.Is(err, fatal) {
				t.Errorf("err = %v, want %v", err, fatal)
			}
		}
	}
	api := &fakeAPI{nodes: raw, renderErr: context.Canceled}
	s := newTestService(t, api, &fakeStore{})
	connected(t, s)
	if _, err := s.Import(context.Background(), "u1", "FILEKEY1234", "1:1"); !errors.Is(err, context.Canceled) {
		t.Errorf("cancel: err = %v", err)
	}
}

func TestImportRejectsNonContainerRoot(t *testing.T) {
	for _, typ := range []string{"CANVAS", "TEXT", "VECTOR", "RECTANGLE", "DOCUMENT", ""} {
		api := &fakeAPI{nodes: json.RawMessage(`{"id":"1:2","type":"` + typ + `","children":[]}`)}
		s := newTestService(t, api, &fakeStore{})
		connected(t, s)
		if _, err := s.Import(context.Background(), "u1", "FILEKEY1234", "1:2"); !errors.Is(err, ErrBadRequest) {
			t.Errorf("type %q: err = %v, want bad request", typ, err)
		}
	}
	for _, typ := range []string{"FRAME", "COMPONENT", "COMPONENT_SET", "INSTANCE", "GROUP", "SECTION"} {
		api := &fakeAPI{nodes: json.RawMessage(`{"id":"1:2","type":"` + typ + `","children":[]}`)}
		s := newTestService(t, api, &fakeStore{})
		connected(t, s)
		if _, err := s.Import(context.Background(), "u1", "FILEKEY1234", "1:2"); err != nil {
			t.Errorf("type %q: err = %v", typ, err)
		}
	}
}

func TestStatusAvailability(t *testing.T) {
	noKey := NewService(&fakeStore{}, nil, &fakeAPI{}, &fakeUploader{}, fakeDownload)
	st, err := noKey.Status(context.Background(), "u1")
	if err != nil || st.Available || st.Connected {
		t.Errorf("no key: st=%+v err=%v", st, err)
	}
	s := newTestService(t, &fakeAPI{}, &fakeStore{})
	st, err = s.Status(context.Background(), "u1")
	if err != nil || !st.Available || st.Connected {
		t.Errorf("key, not connected: st=%+v err=%v", st, err)
	}
	connected(t, s)
	st, err = s.Status(context.Background(), "u1")
	if err != nil || !st.Available || !st.Connected || st.AccountHandle != "ada" {
		t.Errorf("connected: st=%+v err=%v", st, err)
	}
	if b, _ := json.Marshal(st); !strings.Contains(string(b), `"available":true`) {
		t.Errorf("json = %s", b)
	}
}
