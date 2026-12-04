package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"conman-backend/internal/buildinfo"
	"conman-backend/internal/models"

	"github.com/glebarez/sqlite"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

func bootstrapTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(1)
	if err := db.AutoMigrate(&models.User{}); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestHandleVersionReportsBuildVersionWithoutAuth(t *testing.T) {
	// The release smoke test and air-gapped operators both read this route
	// before any credential exists, so it must answer anonymously and must
	// carry the ldflags-injected version rather than a stale constant.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/version", nil)
	rec := httptest.NewRecorder()
	handleVersion(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}

	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("body %q is not JSON: %v", rec.Body.String(), err)
	}
	if body["version"] != buildinfo.Version {
		t.Errorf("version = %q, want %q", body["version"], buildinfo.Version)
	}
	if body["app"] != buildinfo.AppName {
		t.Errorf("app = %q, want %q", body["app"], buildinfo.AppName)
	}
	// Only the version may be disclosed.
	if len(body) != 2 {
		t.Errorf("response leaked extra fields: %v", body)
	}
}

func TestEnsureInitialAdminRequiresPasswordOnlyForEmptyDatabase(t *testing.T) {
	db := bootstrapTestDB(t)
	if err := ensureInitialAdmin(db, "admin@example.test", ""); err == nil {
		t.Fatal("expected bootstrap to require a strong password when no admin exists")
	}

	admin := models.User{Email: "existing@example.test", Password: "existing-hash", Role: "admin"}
	if err := db.Create(&admin).Error; err != nil {
		t.Fatal(err)
	}

	if err := ensureInitialAdmin(db, "admin@example.test", ""); err != nil {
		t.Fatalf("existing administrator must not require ADMIN_PASSWORD: %v", err)
	}

	var unchanged models.User
	if err := db.First(&unchanged, admin.ID).Error; err != nil {
		t.Fatal(err)
	}
	if unchanged.Email != admin.Email || unchanged.Password != admin.Password || unchanged.Role != admin.Role {
		t.Fatalf("existing administrator changed on restart: got %#v", unchanged)
	}
}

func TestEnsureInitialAdminSeedsWithExplicitStrongPassword(t *testing.T) {
	db := bootstrapTestDB(t)
	password := "P@ssphrase-2026-admin"

	if err := ensureInitialAdmin(db, "admin@example.test", password); err != nil {
		t.Fatalf("ensureInitialAdmin() error = %v", err)
	}

	var admin models.User
	if err := db.Where("email = ?", "admin@example.test").First(&admin).Error; err != nil {
		t.Fatal(err)
	}
	if admin.Role != "admin" {
		t.Fatalf("role = %q, want admin", admin.Role)
	}
	if err := bcrypt.CompareHashAndPassword([]byte(admin.Password), []byte(password)); err != nil {
		t.Fatalf("initial password was not stored as a matching bcrypt hash: %v", err)
	}
}
