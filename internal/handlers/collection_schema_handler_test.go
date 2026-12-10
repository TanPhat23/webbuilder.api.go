package handlers

import (
	"context"
	"encoding/json"
	"io"
	"net/http/httptest"
	"testing"

	"my-go-app/internal/models"
	"my-go-app/internal/repositories"

	"github.com/gofiber/fiber/v3"
)

type schemaContentTypeRepoStub struct {
	repositories.ContentTypeRepositoryInterface
	byKey map[string]*models.ContentType
}

func (s *schemaContentTypeRepoStub) GetByProjectAndSlugOrID(_ context.Context, projectID, slugOrID string) (*models.ContentType, error) {
	if ct, ok := s.byKey[projectID+"/"+slugOrID]; ok {
		return ct, nil
	}
	return nil, repositories.ErrContentTypeNotFound
}

func TestPublicCollectionSchema(t *testing.T) {
	open := &models.ContentType{Id: "ct-1", Slug: "products", Name: "Products", PublicRead: true,
		Fields: []models.ContentField{{Name: "price", Type: "number"}, {Name: "title", Type: "text", Required: true}}}
	closed := &models.ContentType{Id: "ct-2", Slug: "orders", Name: "Orders"}
	app := fiber.New()
	h := NewPublicCollectionSchemaHandler(&schemaContentTypeRepoStub{byKey: map[string]*models.ContentType{
		"p1/products": open, "p1/ct-1": open, "p1/orders": closed,
	}})
	app.Get("/public/projects/:projectId/collections/:collection/schema", h.Get)

	get := func(path string) (int, []byte) {
		res, err := app.Test(httptest.NewRequest("GET", path, nil))
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		return res.StatusCode, body
	}

	for _, key := range []string{"products", "ct-1"} {
		status, body := get("/public/projects/p1/collections/" + key + "/schema")
		if status != fiber.StatusOK {
			t.Fatalf("%s: status %d (%s)", key, status, body)
		}
		var schema CollectionSchema
		if err := json.Unmarshal(body, &schema); err != nil {
			t.Fatal(err)
		}
		want := CollectionSchema{ID: "ct-1", Slug: "products", Name: "Products", Fields: []CollectionSchemaField{
			{Name: "price", Type: "number"}, {Name: "title", Type: "text", Required: true},
		}}
		if schema.ID != want.ID || schema.Slug != want.Slug || len(schema.Fields) != 2 || schema.Fields[0] != want.Fields[0] || schema.Fields[1] != want.Fields[1] {
			t.Fatalf("%s: schema %+v, want %+v", key, schema, want)
		}
	}
	for _, path := range []string{"/public/projects/p1/collections/orders/schema", "/public/projects/p1/collections/nope/schema"} {
		if status, _ := get(path); status != fiber.StatusNotFound {
			t.Fatalf("%s: status %d, want 404", path, status)
		}
	}
}
