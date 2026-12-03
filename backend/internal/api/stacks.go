package api

import (
	"conman-backend/internal/models"
	"conman-backend/internal/service"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"gorm.io/gorm"
)

type StackHandler struct {
	DB             *gorm.DB
	ComposeService *service.ComposeService
}

func NewStackHandler(db *gorm.DB) *StackHandler {
	// Crash recovery: an async deploy/update interrupted by a server restart
	// would otherwise leave the row stuck in deploying/updating forever (the
	// claim guard below then rejects every new operation on it).
	db.Model(&models.Stack{}).
		Where("status IN ?", []string{"deploying", "updating", "stopping"}).
		Updates(map[string]interface{}{
			"status":  "error",
			"message": "interrupted by server restart",
		})

	return &StackHandler{
		DB:             db,
		ComposeService: service.NewComposeService(),
	}
}

// claimStack attempts an atomic status transition (4a, 4c). It only succeeds
// when the stack currently sits in one of fromStatuses; RowsAffected == 0
// means the stack does not exist or is mid-operation (deploying/updating), so
// the caller must reject with 409 instead of starting a second concurrent
// operation. Updates are targeted (status/message only) so a stale request-
// scoped copy can never clobber unrelated columns via Save.
func (h *StackHandler) claimStack(id uint, fromStatuses []string, status, message string, extra map[string]interface{}) bool {
	fields := map[string]interface{}{"status": status, "message": message}
	for k, v := range extra {
		fields[k] = v
	}
	res := h.DB.Model(&models.Stack{}).
		Where("id = ? AND status IN ?", id, fromStatuses).
		Updates(fields)
	return res.Error == nil && res.RowsAffected > 0
}

// setStackStatus writes the final status of an async operation as a targeted
// update so concurrent writers (or a stale stack copy) can't overwrite
// unrelated columns.
func (h *StackHandler) setStackStatus(id uint, status, message string) {
	h.DB.Model(&models.Stack{}).Where("id = ?", id).Updates(map[string]interface{}{
		"status":  status,
		"message": message,
	})
}

type CreateStackRequest struct {
	Name           string `json:"name"`
	ComposeContent string `json:"compose_content"`
	EnvContent     string `json:"env_content"`
}

// StackResponse deliberately omits EnvContent. Stack environment values can
// contain credentials and are available only from the dedicated,
// permission-checked GetStackEnvironment endpoint.
type StackResponse struct {
	ID             uint           `json:"ID"`
	CreatedAt      time.Time      `json:"CreatedAt"`
	UpdatedAt      time.Time      `json:"UpdatedAt"`
	DeletedAt      gorm.DeletedAt `json:"DeletedAt"`
	Name           string         `json:"Name"`
	ComposeContent string         `json:"ComposeContent"`
	Status         string         `json:"Status"`
	Message        string         `json:"Message"`
}

func toStackResponse(stack models.Stack) StackResponse {
	return StackResponse{
		ID:             stack.ID,
		CreatedAt:      stack.CreatedAt,
		UpdatedAt:      stack.UpdatedAt,
		DeletedAt:      stack.DeletedAt,
		Name:           stack.Name,
		ComposeContent: stack.ComposeContent,
		Status:         stack.Status,
		Message:        stack.Message,
	}
}

func (h *StackHandler) RegisterRoutes(
	r chi.Router,
	requirePermission func(obj, act string) func(http.Handler) http.Handler,
	requireFeature func(string) func(http.Handler) http.Handler,
) {
	r.Route("/stacks", func(r chi.Router) {
		r.Use(requireFeature("stacks"))
		r.Group(func(r chi.Router) {
			r.Use(requirePermission("stacks", "read"))
			r.Get("/", h.ListStacks)
			r.Get("/{id}", h.GetStack)
		})
		r.Group(func(r chi.Router) {
			r.Use(requirePermission("stacks_secrets", "read"))
			r.Get("/{id}/environment", h.GetStackEnvironment)
		})
		r.Group(func(r chi.Router) {
			r.Use(requirePermission("stacks", "write"))
			r.Post("/", h.CreateStack)
			r.Put("/{id}", h.UpdateStack)
			r.Post("/{id}/stop", h.StopStack)
			r.Delete("/{id}", h.DeleteStack)
			r.Post("/{id}/webhook", h.DeployStack)
			r.Post("/{id}/webhook-secret", h.RegenerateWebhookSecret)
		})
	})
}

func (h *StackHandler) ListStacks(w http.ResponseWriter, r *http.Request) {
	var stacks []models.Stack
	if err := h.DB.Find(&stacks).Error; err != nil {
		http.Error(w, "Failed to list stacks", http.StatusInternalServerError)
		return
	}
	resp := make([]StackResponse, len(stacks))
	for i := range stacks {
		stackStatus := stacks[i].Status
		if stackStatus != "deploying" && stackStatus != "updating" && stackStatus != "stopping" {
			if runtimeStatus, err := h.ComposeService.GetStatus(&stacks[i]); err == nil {
				stackStatus = runtimeStatus
			}
		}
		respStack := toStackResponse(stacks[i])
		respStack.Status = stackStatus
		resp[i] = respStack
	}
	WriteJSON(w, http.StatusOK, resp)
}

func (h *StackHandler) CreateStack(w http.ResponseWriter, r *http.Request) {
	var req CreateStackRequest
	if err := ReadJSON(w, r, &req); err != nil {
		http.Error(w, "Invalid request", http.StatusBadRequest)
		return
	}

	if err := service.ValidateStackName(req.Name); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	webhookSecret, err := generateWebhookSecret()
	if err != nil {
		http.Error(w, "Failed to generate webhook secret", http.StatusInternalServerError)
		return
	}

	stack := models.Stack{
		Name:           req.Name,
		ComposeContent: req.ComposeContent,
		EnvContent:     req.EnvContent,
		Status:         "deploying",
		WebhookSecret:  webhookSecret,
	}

	if err := h.DB.Create(&stack).Error; err != nil {
		http.Error(w, "Failed to create stack record", http.StatusInternalServerError)
		return
	}

	// Async deploy. The goroutine owns its own copy of the row and writes
	// only status/message, so it can neither race with the response encoder
	// nor clobber columns with a stale full-row Save.
	deployStack := stack
	go func() {
		err := h.ComposeService.Deploy(&deployStack)
		if err != nil {
			h.setStackStatus(deployStack.ID, "error", err.Error())
		} else {
			h.setStackStatus(deployStack.ID, "active", "Deployed successfully")
		}
	}()

	// WebhookSecret is json:"-" on models.Stack, so it never leaks on any
	// other read (ListStacks/GetStack). Show it exactly once, here at creation.
	WriteJSON(w, http.StatusOK, struct {
		StackResponse
		WebhookSecret string `json:"webhook_secret"`
	}{StackResponse: toStackResponse(stack), WebhookSecret: webhookSecret})
}

// generateWebhookSecret returns a random 32-byte hex string for HMAC-signing
// webhook deploy calls.
func generateWebhookSecret() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func (h *StackHandler) StopStack(w http.ResponseWriter, r *http.Request) {
	idStr := chi.URLParam(r, "id")
	id, _ := strconv.Atoi(idStr)
	var stack models.Stack
	if err := h.DB.First(&stack, id).Error; err != nil {
		http.Error(w, "Stack not found", http.StatusNotFound)
		return
	}

	// Claim the transition atomically: reject with 409 if the stack is
	// mid-deploy/update so a stop can't race an in-flight operation.
	if !h.claimStack(stack.ID, []string{"active", "stopped", "error", ""}, "stopping", "Stop requested", nil) {
		http.Error(w, "Stack is currently deploying or updating; try again when the operation completes", http.StatusConflict)
		return
	}

	stopStack := stack
	stopStack.Status = "stopping"
	go func() {
		err := h.ComposeService.Down(&stopStack)
		if err != nil {
			h.setStackStatus(stopStack.ID, "error", err.Error())
		} else {
			h.setStackStatus(stopStack.ID, "stopped", "Stopped successfully")
		}
	}()

	w.WriteHeader(http.StatusOK)
	w.Write([]byte(`{"status":"stopping"}`))
}

func (h *StackHandler) DeleteStack(w http.ResponseWriter, r *http.Request) {
	idStr := chi.URLParam(r, "id")
	id, _ := strconv.Atoi(idStr)
	var stack models.Stack
	if err := h.DB.First(&stack, id).Error; err != nil {
		http.Error(w, "Stack not found", http.StatusNotFound)
		return
	}

	// Stop and Remove
	// Currently Down removes active resources.
	// What about files?

	// First Down
	h.ComposeService.Down(&stack)

	if err := h.DB.Delete(&stack).Error; err != nil {
		http.Error(w, "Failed to delete stack", http.StatusInternalServerError)
		return
	}

	w.WriteHeader(http.StatusOK)
}

func (h *StackHandler) GetStack(w http.ResponseWriter, r *http.Request) {
	idStr := chi.URLParam(r, "id")
	id, _ := strconv.Atoi(idStr)
	var stack models.Stack
	if err := h.DB.First(&stack, id).Error; err != nil {
		http.Error(w, "Stack not found", http.StatusNotFound)
		return
	}

	// Get containers
	containers, _ := h.ComposeService.GetContainers(&stack)

	// Return a safe composite response without the stored .env content.
	resp := struct {
		StackResponse
		Containers []service.ContainerInfo `json:"containers"`
	}{
		StackResponse: toStackResponse(stack),
		Containers:    containers,
	}
	WriteJSON(w, http.StatusOK, resp)
}

func (h *StackHandler) GetStackEnvironment(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil {
		ErrorJSON(w, http.StatusBadRequest, "Invalid stack ID")
		return
	}
	var stack models.Stack
	if err := h.DB.First(&stack, id).Error; err != nil {
		ErrorJSON(w, http.StatusNotFound, "Stack not found")
		return
	}
	WriteJSON(w, http.StatusOK, map[string]string{"env_content": stack.EnvContent})
}

func (h *StackHandler) UpdateStack(w http.ResponseWriter, r *http.Request) {
	idStr := chi.URLParam(r, "id")
	id, _ := strconv.Atoi(idStr)
	var stack models.Stack
	if err := h.DB.First(&stack, id).Error; err != nil {
		http.Error(w, "Stack not found", http.StatusNotFound)
		return
	}

	var req struct {
		Name           string  `json:"name"`
		ComposeContent string  `json:"compose_content"`
		EnvContent     *string `json:"env_content"`
	}
	if err := ReadJSON(w, r, &req); err != nil {
		http.Error(w, "Invalid request", http.StatusBadRequest)
		return
	}

	// Update DB fields and claim the transition atomically (targeted update:
	// no full-row Save, no second concurrent operation).
	fields := map[string]interface{}{
		"compose_content": req.ComposeContent,
		"status":          "updating",
		"message":         "Update requested",
	}
	if req.EnvContent != nil {
		fields["env_content"] = *req.EnvContent
	}
	// Name change not supported for now as it implies dir change
	if !h.claimStack(stack.ID, []string{"active", "stopped", "error", ""}, "updating", "Update requested", fields) {
		http.Error(w, "Stack is currently deploying or updating; try again when the operation completes", http.StatusConflict)
		return
	}

	// Redeploy with a private copy carrying the pending content, so the
	// goroutine never shares mutable state with request handling.
	stack.ComposeContent = req.ComposeContent
	if req.EnvContent != nil {
		stack.EnvContent = *req.EnvContent
	}
	stack.Status = "updating"
	go func() {
		err := h.ComposeService.Deploy(&stack)
		if err != nil {
			h.setStackStatus(stack.ID, "error", err.Error())
		} else {
			h.setStackStatus(stack.ID, "active", "Updated successfully")
		}
	}()

	WriteJSON(w, http.StatusOK, toStackResponse(stack))
}

// DeployStack triggers a redeploy from the authenticated dashboard (the
// "Deploy" button in StackDetails). No signature required — this route is
// already behind JWT auth + RBAC + the "stacks" license feature.
func (h *StackHandler) DeployStack(w http.ResponseWriter, r *http.Request) {
	idStr := chi.URLParam(r, "id")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		http.Error(w, "Invalid stack ID", http.StatusBadRequest)
		return
	}

	var stack models.Stack
	if err := h.DB.First(&stack, id).Error; err != nil {
		http.Error(w, "Stack not found", http.StatusNotFound)
		return
	}

	// Claim the transition atomically — 409 if already deploying/updating.
	if !h.claimStack(stack.ID, []string{"active", "stopped", "error", ""}, "deploying", "Deployment triggered", nil) {
		http.Error(w, "Stack is currently deploying or updating; try again when the operation completes", http.StatusConflict)
		return
	}
	stack.Status = "deploying"
	stack.Message = "Deployment triggered"

	deployStack := stack
	go func() {
		err := h.ComposeService.Deploy(&deployStack)
		if err != nil {
			h.setStackStatus(deployStack.ID, "error", "Deployment failed: "+err.Error())
		} else {
			h.setStackStatus(deployStack.ID, "active", "Deployed successfully")
		}
	}()

	WriteJSON(w, http.StatusOK, map[string]interface{}{
		"status":  "triggered",
		"stack":   stack.Name,
		"message": "Stack redeployment triggered",
	})
}

// RegenerateWebhookSecret issues a new webhook secret for a stack, invalidating
// the old one. The new secret is shown exactly once, in this response.
func (h *StackHandler) RegenerateWebhookSecret(w http.ResponseWriter, r *http.Request) {
	idStr := chi.URLParam(r, "id")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		http.Error(w, "Invalid stack ID", http.StatusBadRequest)
		return
	}

	var stack models.Stack
	if err := h.DB.First(&stack, id).Error; err != nil {
		http.Error(w, "Stack not found", http.StatusNotFound)
		return
	}

	secret, err := generateWebhookSecret()
	if err != nil {
		http.Error(w, "Failed to generate webhook secret", http.StatusInternalServerError)
		return
	}
	stack.WebhookSecret = secret
	// Targeted update: a full-row Save could clobber status/message written
	// concurrently by an async deploy goroutine.
	if err := h.DB.Model(&models.Stack{}).Where("id = ?", stack.ID).Update("webhook_secret", secret).Error; err != nil {
		http.Error(w, "Failed to save webhook secret", http.StatusInternalServerError)
		return
	}

	WriteJSON(w, http.StatusOK, map[string]string{"webhook_secret": secret})
}

// WebhookDeploy triggers an automatic stack redeploy for CI/CD pipelines.
// This route is unauthenticated (no JWT/API key) by design — CI/CD systems
// call it directly — so it MUST verify the request itself: the caller signs
// the raw request body with the stack's WebhookSecret and sends the result as
//
//	X-Webhook-Signature: sha256=<hex HMAC-SHA256 of body>
//
// A stack with no WebhookSecret (shouldn't happen for anything created after
// this change, but covers pre-existing rows) rejects all webhook calls.
func (h *StackHandler) WebhookDeploy(w http.ResponseWriter, r *http.Request) {
	idStr := chi.URLParam(r, "id")
	id, err := strconv.Atoi(idStr)
	if err != nil {
		http.Error(w, "Invalid stack ID", http.StatusBadRequest)
		return
	}

	var stack models.Stack
	if err := h.DB.First(&stack, id).Error; err != nil {
		http.Error(w, "Stack not found", http.StatusNotFound)
		return
	}

	if stack.WebhookSecret == "" {
		http.Error(w, "Webhook not configured for this stack — recreate it to get a webhook secret", http.StatusForbidden)
		return
	}

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		http.Error(w, "Failed to read request body", http.StatusBadRequest)
		return
	}
	defer r.Body.Close()

	sigHeader := r.Header.Get("X-Webhook-Signature")
	const sigPrefix = "sha256="
	if !strings.HasPrefix(sigHeader, sigPrefix) {
		http.Error(w, "Missing or malformed X-Webhook-Signature header", http.StatusUnauthorized)
		return
	}
	providedSig, err := hex.DecodeString(strings.TrimPrefix(sigHeader, sigPrefix))
	if err != nil {
		http.Error(w, "Malformed X-Webhook-Signature header", http.StatusUnauthorized)
		return
	}

	mac := hmac.New(sha256.New, []byte(stack.WebhookSecret))
	mac.Write(body)
	expectedSig := mac.Sum(nil)

	if subtle.ConstantTimeCompare(providedSig, expectedSig) != 1 {
		http.Error(w, "Invalid webhook signature", http.StatusUnauthorized)
		return
	}

	// Claim the transition atomically — 409 if already deploying/updating.
	if !h.claimStack(stack.ID, []string{"active", "stopped", "error", ""}, "deploying", "Webhook deployment triggered", nil) {
		http.Error(w, "Stack is currently deploying or updating; try again when the operation completes", http.StatusConflict)
		return
	}
	stack.Status = "deploying"
	stack.Message = "Webhook deployment triggered"

	deployStack := stack
	go func() {
		err := h.ComposeService.Deploy(&deployStack)
		if err != nil {
			h.setStackStatus(deployStack.ID, "error", "Webhook deployment failed: "+err.Error())
		} else {
			h.setStackStatus(deployStack.ID, "active", "Deployed via webhook successfully")
		}
	}()

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"status":  "triggered",
		"stack":   stack.Name,
		"message": "Stack redeployment triggered via webhook",
	})
}
