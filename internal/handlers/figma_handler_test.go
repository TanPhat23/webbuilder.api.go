package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"

	"my-go-app/internal/figma"
)

type figmaManagerStub struct {
	status     figma.Status
	connectErr error
	importErr  error
	gotImport  [3]string
}

func (s *figmaManagerStub) Status(context.Context, string) (figma.Status, error) {
	return s.status, nil
}
func (s *figmaManagerStub) Connect(_ context.Context, _, _ string) (figma.Status, error) {
	if s.connectErr != nil {
		return figma.Status{}, s.connectErr
	}
	return figma.Status{Available: true, Connected: true, AccountHandle: "ada"}, nil
}
func (s *figmaManagerStub) Disconnect(context.Context, string) error { return nil }
func (s *figmaManagerStub) Import(_ context.Context, userID, fileKey, nodeID string) (*figma.ImportResult, error) {
	s.gotImport = [3]string{userID, fileKey, nodeID}
	if s.importErr != nil {
		return nil, s.importErr
	}
	return &figma.ImportResult{Document: json.RawMessage(`{"id":"1:1"}`), Assets: map[string]string{}, Warnings: []string{}}, nil
}

func figmaApp(stub *figmaManagerStub) *fiber.App {
	app := fiber.New()
	h := NewFigmaHandler(stub)
	app.Use(func(c fiber.Ctx) error { c.Locals("userId", "user-1"); return c.Next() })
	app.Get("/integrations/figma", h.Status)
	app.Put("/integrations/figma", h.Connect)
	app.Delete("/integrations/figma", h.Disconnect)
	app.Post("/projects/:projectid/figma/import", h.Import)
	return app
}

func doJSON(t *testing.T, app *fiber.App, method, url, body string) (int, string) {
	t.Helper()
	req := httptest.NewRequest(method, url, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw)
}

func TestFigmaConnectNeverEchoesToken(t *testing.T) {
	status, body := doJSON(t, figmaApp(&figmaManagerStub{}), "PUT", "/integrations/figma", `{"token":"figd_supersecret"}`)
	if status != 200 || strings.Contains(body, "figd_supersecret") || !strings.Contains(body, `"accountHandle":"ada"`) {
		t.Fatalf("status=%d body=%s", status, body)
	}
}

func TestFigmaErrorsUseCodes(t *testing.T) {
	status, body := doJSON(t, figmaApp(&figmaManagerStub{connectErr: figma.ErrTokenInvalid}), "PUT", "/integrations/figma", `{"token":"x"}`)
	if status != 400 || !strings.Contains(body, `"error":"figma_token_invalid"`) {
		t.Fatalf("connect: status=%d body=%s", status, body)
	}
	status, body = doJSON(t, figmaApp(&figmaManagerStub{importErr: figma.ErrTooLarge}), "POST", "/projects/p1/figma/import", `{"fileKey":"FILEKEY1234","nodeId":"1:2"}`)
	if status != 413 || !strings.Contains(body, `"error":"figma_too_large"`) {
		t.Fatalf("import: status=%d body=%s", status, body)
	}
	status, _ = doJSON(t, figmaApp(&figmaManagerStub{importErr: errors.New("db down")}), "POST", "/projects/p1/figma/import", `{"fileKey":"FILEKEY1234","nodeId":"1:2"}`)
	if status != 500 {
		t.Fatalf("unknown error: status=%d", status)
	}
}

func TestFigmaImportPassesUserAndTarget(t *testing.T) {
	stub := &figmaManagerStub{}
	status, body := doJSON(t, figmaApp(stub), "POST", "/projects/p1/figma/import", `{"fileKey":"FILEKEY1234","nodeId":"1:2"}`)
	if status != 200 || !strings.Contains(body, `"document":{"id":"1:1"}`) {
		t.Fatalf("status=%d body=%s", status, body)
	}
	if stub.gotImport != [3]string{"user-1", "FILEKEY1234", "1:2"} {
		t.Fatalf("Import got %v", stub.gotImport)
	}
}

func TestFigmaStatusReportsAvailability(t *testing.T) {
	status, body := doJSON(t, figmaApp(&figmaManagerStub{}), "GET", "/integrations/figma", "")
	if status != 200 || !strings.Contains(body, `"available":false`) || !strings.Contains(body, `"connected":false`) {
		t.Fatalf("unavailable: status=%d body=%s", status, body)
	}
	stub := &figmaManagerStub{status: figma.Status{Available: true, Connected: true, AccountHandle: "ada"}}
	status, body = doJSON(t, figmaApp(stub), "GET", "/integrations/figma", "")
	if status != 200 || !strings.Contains(body, `"available":true`) || !strings.Contains(body, `"accountHandle":"ada"`) {
		t.Fatalf("available: status=%d body=%s", status, body)
	}
}
