package api

import (
	"conman-backend/internal/models"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"gorm.io/gorm"
)

type EnvironmentHandler struct {
	db *gorm.DB
}

type EnvironmentResponse struct {
	ID                  uint      `json:"ID"`
	CreatedAt           time.Time `json:"CreatedAt"`
	UpdatedAt           time.Time `json:"UpdatedAt"`
	Name                string    `json:"Name"`
	APIURL              string    `json:"APIURL"`
	AuthTokenConfigured bool      `json:"auth_token_configured"`
	IsLocal             bool      `json:"IsLocal"`
}

func NewEnvironmentHandler(db *gorm.DB) *EnvironmentHandler {
	return &EnvironmentHandler{db: db}
}

func toEnvironmentResponse(env models.Environment) EnvironmentResponse {
	return EnvironmentResponse{
		ID:                  env.ID,
		CreatedAt:           env.CreatedAt,
		UpdatedAt:           env.UpdatedAt,
		Name:                env.Name,
		APIURL:              env.APIURL,
		AuthTokenConfigured: env.AuthToken != "",
		IsLocal:             env.IsLocal,
	}
}

func (h *EnvironmentHandler) RegisterRoutes(r chi.Router, requirePermission func(obj, act string) func(http.Handler) http.Handler) {
	r.Route("/environments", func(r chi.Router) {
		r.Group(func(r chi.Router) {
			r.Use(requirePermission("environments", "read"))
			r.Get("/", h.ListEnvironments)
		})
		r.Group(func(r chi.Router) {
			r.Use(requirePermission("environments", "write"))
			r.Post("/", h.CreateEnvironment)
			r.Delete("/{id}", h.DeleteEnvironment)
		})
	})
}

func (h *EnvironmentHandler) ListEnvironments(w http.ResponseWriter, r *http.Request) {
	var envs []models.Environment
	if err := h.db.Find(&envs).Error; err != nil {
		ErrorJSON(w, http.StatusInternalServerError, err.Error())
		return
	}
	resp := make([]EnvironmentResponse, len(envs))
	for i := range envs {
		resp[i] = toEnvironmentResponse(envs[i])
	}
	WriteJSON(w, http.StatusOK, resp)
}

func (h *EnvironmentHandler) CreateEnvironment(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name      string `json:"name"`
		APIURL    string `json:"api_url"`
		AuthToken string `json:"auth_token"`
		IsLocal   bool   `json:"is_local"`
	}

	if err := ReadJSON(w, r, &req); err != nil {
		ErrorJSON(w, http.StatusBadRequest, "Invalid request body")
		return
	}

	env := models.Environment{
		Name:      req.Name,
		APIURL:    req.APIURL,
		AuthToken: req.AuthToken,
		IsLocal:   req.IsLocal,
	}

	if err := h.db.Create(&env).Error; err != nil {
		ErrorJSON(w, http.StatusInternalServerError, "Failed to create environment: "+err.Error())
		return
	}

	WriteJSON(w, http.StatusCreated, toEnvironmentResponse(env))
}

func (h *EnvironmentHandler) DeleteEnvironment(w http.ResponseWriter, r *http.Request) {
	idStr := chi.URLParam(r, "id")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		ErrorJSON(w, http.StatusBadRequest, "Invalid ID")
		return
	}

	if err := h.db.Delete(&models.Environment{}, id).Error; err != nil {
		ErrorJSON(w, http.StatusInternalServerError, "Failed to delete environment")
		return
	}

	WriteJSON(w, http.StatusOK, map[string]string{"message": "Environment deleted"})
}
