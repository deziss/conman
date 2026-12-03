package main

import (
	"testing"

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
