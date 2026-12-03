package api

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"conman-backend/internal/models"
	"conman-backend/internal/service"

	"github.com/glebarez/sqlite"
	"github.com/go-chi/chi/v5"
	"gorm.io/gorm"
)

func newStackTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&models.Stack{}); err != nil {
		t.Fatalf("migrate stack: %v", err)
	}
	return db
}

func serviceForTest(t *testing.T) *service.ComposeService {
	t.Helper()
	dir, err := os.MkdirTemp(".", ".stack-test-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return &service.ComposeService{DataDir: dir}
}

func TestStoppingStackRejectsUpdateAndRedeploy(t *testing.T) {
	db := newStackTestDB(t)
	stack := models.Stack{Name: "test-stack", Status: "stopping", ComposeContent: "services: {}"}
	if err := db.Create(&stack).Error; err != nil {
		t.Fatal(err)
	}
	handler := &StackHandler{DB: db, ComposeService: serviceForTest(t)}

	t.Run("update", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPut, "/stacks/"+strconv.Itoa(int(stack.ID)),
			strings.NewReader(`{"compose_content":"services:\n  app:\n    image: alpine\n","env_content":""}`))
		rec := httptest.NewRecorder()
		router := chi.NewRouter()
		router.Put("/stacks/{id}", handler.UpdateStack)
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusConflict {
			t.Fatalf("update status = %d, want 409; body=%q", rec.Code, rec.Body.String())
		}
	})

	t.Run("redeploy", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/stacks/"+strconv.Itoa(int(stack.ID))+"/webhook", nil)
		rec := httptest.NewRecorder()
		router := chi.NewRouter()
		router.Post("/stacks/{id}/webhook", handler.DeployStack)
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusConflict {
			t.Fatalf("redeploy status = %d, want 409; body=%q", rec.Code, rec.Body.String())
		}
	})
}

func TestUpdateStackPersistsExplicitEmptyEnvironment(t *testing.T) {
	db := newStackTestDB(t)
	stack := models.Stack{
		Name:           "clear-env",
		Status:         "active",
		ComposeContent: "services:\n  app:\n    image: alpine\n",
		EnvContent:     "SECRET=keep",
	}
	if err := db.Create(&stack).Error; err != nil {
		t.Fatal(err)
	}
	handler := &StackHandler{DB: db, ComposeService: serviceForTest(t)}

	req := httptest.NewRequest(http.MethodPut, "/stacks/"+strconv.Itoa(int(stack.ID)),
		strings.NewReader(`{"compose_content":"services:\n  app:\n    image: alpine\n","env_content":""}`))
	rec := httptest.NewRecorder()
	router := chi.NewRouter()
	router.Put("/stacks/{id}", handler.UpdateStack)
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("update status = %d, want 200; body=%q", rec.Code, rec.Body.String())
	}
	time.Sleep(100 * time.Millisecond)

	var got models.Stack
	if err := db.First(&got, stack.ID).Error; err != nil {
		t.Fatal(err)
	}
	if got.EnvContent != "" {
		t.Fatalf("EnvContent = %q, want empty", got.EnvContent)
	}
}
