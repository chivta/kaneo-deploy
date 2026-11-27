package webhook

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log"
	"net/http"

	"github.com/chivta/kaneo-deploy/relay/internal/kaneo"
	"github.com/chivta/kaneo-deploy/relay/internal/store"
)

const (
	signatureHeader = "X-Kaneo-Signature"
	maxBodyBytes    = 1 << 20
	defaultPriority = "no-priority"
	sourceLinkLabel = "Source: "
)

type payload struct {
	Event string `json:"event"`
	Task  struct {
		ID       string  `json:"id"`
		Title    string  `json:"title"`
		Status   *string `json:"status"`
		Priority *string `json:"priority"`
		URL      string  `json:"url"`
	} `json:"task"`
	Actor struct {
		Name *string `json:"name"`
	} `json:"actor"`
	Data struct {
		Description    *string `json:"description"`
		NewStatus      string  `json:"newStatus"`
		NewPriority    string  `json:"newPriority"`
		NewTitle       string  `json:"newTitle"`
		NewDescription *string `json:"newDescription"`
		NewDueDate     *string `json:"newDueDate"`
		Comment        string  `json:"comment"`
	} `json:"data"`
}

type Handler struct {
	secret string
	kaneo  *kaneo.Client
	store  *store.Store
}

func New(secret string, k *kaneo.Client, s *store.Store) *Handler {
	return &Handler{secret: secret, kaneo: k, store: s}
}

func (h *Handler) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("POST /relay/{projectID}", h.relay)
	return mux
}

func (h *Handler) relay(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if err != nil {
		http.Error(w, "bad body", http.StatusBadRequest)
		return
	}
	if !h.validSignature(body, r.Header.Get(signatureHeader)) {
		http.Error(w, "bad signature", http.StatusUnauthorized)
		return
	}
	var p payload
	if err := json.Unmarshal(body, &p); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	if err := h.handle(r.PathValue("projectID"), &p); err != nil {
		log.Printf("event %s task %s: %v", p.Event, p.Task.ID, err)
		http.Error(w, "relay failed", http.StatusBadGateway)
		return
	}
	w.WriteHeader(http.StatusOK)
}

func (h *Handler) validSignature(body []byte, signature string) bool {
	mac := hmac.New(sha256.New, []byte(h.secret))
	mac.Write(body)
	return hmac.Equal([]byte(hex.EncodeToString(mac.Sum(nil))), []byte(signature))
}

func (h *Handler) handle(projectID string, p *payload) error {
	switch p.Event {
	case "task.deleted":
		return h.delete(p)
	case "task.created", "task.status_changed", "task.priority_changed", "task.title_changed",
		"task.description_changed", "task.due_date_changed", "task.comment_created":
	default:
		return nil
	}

	mirrorID, found, err := h.store.Get(p.Task.ID)
	if err != nil {
		return err
	}
	if !found {
		description := ""
		if p.Event == "task.created" && p.Data.Description != nil {
			description = *p.Data.Description
		}
		if mirrorID, err = h.create(projectID, p, description); err != nil {
			return err
		}
		if p.Event == "task.created" {
			return nil
		}
	} else if p.Event == "task.created" {
		return nil
	}

	switch p.Event {
	case "task.status_changed":
		return h.kaneo.UpdateStatus(mirrorID, p.Data.NewStatus)
	case "task.priority_changed":
		return h.kaneo.UpdatePriority(mirrorID, p.Data.NewPriority)
	case "task.title_changed":
		return h.kaneo.UpdateTitle(mirrorID, p.Data.NewTitle)
	case "task.description_changed":
		return h.kaneo.UpdateDescription(mirrorID, withSourceLink(deref(p.Data.NewDescription), p.Task.URL))
	case "task.due_date_changed":
		return h.kaneo.UpdateDueDate(mirrorID, deref(p.Data.NewDueDate))
	default:
		return h.kaneo.CreateComment(mirrorID, deref(p.Actor.Name)+": "+p.Data.Comment)
	}
}

func (h *Handler) create(projectID string, p *payload, description string) (string, error) {
	priority := defaultPriority
	if p.Task.Priority != nil {
		priority = *p.Task.Priority
	}
	id, err := h.kaneo.CreateTask(projectID, kaneo.NewTask{
		Title:       p.Task.Title,
		Description: withSourceLink(description, p.Task.URL),
		Priority:    priority,
		Status:      deref(p.Task.Status),
	})
	if err != nil {
		return "", err
	}
	return id, h.store.Put(p.Task.ID, id)
}

func (h *Handler) delete(p *payload) error {
	mirrorID, found, err := h.store.Get(p.Task.ID)
	if err != nil || !found {
		return err
	}
	if err := h.kaneo.DeleteTask(mirrorID); err != nil {
		return err
	}
	return h.store.Delete(p.Task.ID)
}

func withSourceLink(description, url string) string {
	link := sourceLinkLabel + url
	if description == "" {
		return link
	}
	return description + "\n\n" + link
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
