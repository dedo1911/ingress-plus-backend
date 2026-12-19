package routes

import (
	"errors"
	"net/http"
	"time"

	"github.com/dedo1911/ingress-plus-backend/internal/gdpr"
	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/core"
)

// RegisterGDPR wires the self-service data export and account deletion. Both
// act on the caller's own account only: there is no user id in the request,
// the account is whoever the token belongs to. That includes an admin
// impersonation token, which is how a request received by email is served.
// Per-user throttling is a PocketBase rate-limit rule (docs/gdpr.md).
func RegisterGDPR(se *core.ServeEvent) {
	se.Router.GET("/api/gdpr/export", GDPRExport).Bind(apis.RequireAuth("users"))
	se.Router.POST("/api/gdpr/delete", GDPRDelete).Bind(apis.RequireAuth("users"))
}

// GDPRExport returns everything held about the signed-in agent as a ZIP:
// a readable report, the machine-readable data and a field dictionary (see
// gdpr.BuildArchive). Only the user id is logged: the export itself is the
// sensitive part.
func GDPRExport(e *core.RequestEvent) error {
	if e.Auth == nil || e.Auth.Collection().Name != "users" {
		return newErrorResponse(e, errors.New("not a users auth"), http.StatusForbidden, "Sign in with your Ingress Plus account.")
	}

	data, err := gdpr.Export(e.App, e.Auth)
	if err != nil {
		return newErrorResponse(e, err, http.StatusInternalServerError, "export_failed")
	}
	// Built in full before any header is written, so a failure is still a
	// clean JSON 500 instead of a truncated download.
	now := time.Now().UTC()
	archive, err := gdpr.BuildArchive(data, now)
	if err != nil {
		return newErrorResponse(e, err, http.StatusInternalServerError, "export_failed")
	}

	h := e.Response.Header()
	// A fixed, name-free filename: nothing user-controlled reaches the header.
	h.Set("Content-Disposition", `attachment; filename="ingress-plus-export-`+now.Format("2006-01-02")+`.zip"`)
	// Same as listPlugins; Vary because the body depends on the token.
	h.Set("Cache-Control", "private, no-store")
	h.Set("Vary", "Authorization")
	h.Set("X-Content-Type-Options", "nosniff")

	e.App.Logger().Info("gdpr export", "user", e.Auth.Id)
	return e.Blob(http.StatusOK, "application/zip", archive)
}

// GDPRDelete deletes the signed-in agent's account. See gdpr.Delete.
func GDPRDelete(e *core.RequestEvent) error {
	if e.Auth == nil || e.Auth.Collection().Name != "users" {
		return newErrorResponse(e, errors.New("not a users auth"), http.StatusForbidden, "Sign in with your Ingress Plus account.")
	}

	var body struct {
		Confirm string `json:"confirm"`
		// any, not bool: anything other than a literal true, including the
		// string "true", must count as "not acknowledged" rather than a
		// decode error that hides which rule was broken.
		DeletePlugins any `json:"deletePlugins"`
	}
	if err := readSmallJSON(e, &body); err != nil {
		return newErrorResponse(e, err, http.StatusBadRequest, "invalid_body")
	}

	res, err := gdpr.Delete(e.App, e.Auth.Id, body.Confirm, body.DeletePlugins == true)
	switch {
	case errors.Is(err, gdpr.ErrConfirmMismatch):
		return newErrorResponse(e, err, http.StatusBadRequest, "confirm_mismatch")
	case errors.Is(err, gdpr.ErrPluginsNotAcknowledged):
		return newErrorResponse(e, err, http.StatusBadRequest, "plugins_not_acknowledged")
	case err != nil:
		return newErrorResponse(e, err, http.StatusInternalServerError, "delete_failed")
	}

	e.App.Logger().Info("gdpr delete", "user", e.Auth.Id)
	e.Response.Header().Set("Cache-Control", "no-store")
	return e.JSON(http.StatusOK, map[string]any{
		"deleted":              true,
		"pluginsDeleted":       res.PluginsDeleted,
		"nl1331VisitsDeleted":  res.Nl1331VisitsDeleted,
		"nl1331LettersDeleted": res.Nl1331LettersDeleted,
		"mediagress": map[string]any{
			"playersDeleted":   res.PlayersDeleted,
			"mediasAnonymised": res.MediasAnonymised,
			"uploadsDeleted":   res.UploadsDeleted,
		},
	})
}
