package webhook

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"regexp"
	"sync"

	"github.com/chivta/kaneo-deploy/relay/internal/kaneo"
	"github.com/chivta/kaneo-deploy/relay/internal/store"
)

const (
	signatureHeader = "X-Kaneo-Signature"
	maxBodyBytes    = 1 << 20
	defaultPriority = "no-priority"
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
	Project struct {
		ID string `json:"id"`
	} `json:"project"`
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

type Endpoint struct {
	Side      store.Side
	Secret    string
	ProjectID string
	Client    *kaneo.Client
}

type Handler struct {
	local  Endpoint
	remote Endpoint
	store  *store.Store
	mu     sync.Mutex
}

func New(local, remote Endpoint, s *store.Store) *Handler {
	return &Handler{local: local, remote: remote, store: s}
}

func (h *Handler) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("POST /relay/remote", h.relay(h.remote, h.local))
	mux.HandleFunc("POST /relay/local", h.relay(h.local, h.remote))
	return mux
}

func (h *Handler) relay(source, target Endpoint) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
		if err != nil {
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		if !validSignature(source.Secret, body, r.Header.Get(signatureHeader)) {
			http.Error(w, "bad signature", http.StatusUnauthorized)
			return
		}
		var p payload
		if err := json.Unmarshal(body, &p); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		if p.Project.ID != source.ProjectID {
			w.WriteHeader(http.StatusOK)
			return
		}
		h.mu.Lock()
		err = h.handle(source, target, &p)
		h.mu.Unlock()
		if err != nil {
			log.Printf("event %s task %s: %v", p.Event, p.Task.ID, err)
			http.Error(w, "relay failed", http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusOK)
	}
}

func validSignature(secret string, body []byte, signature string) bool {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return hmac.Equal([]byte(hex.EncodeToString(mac.Sum(nil))), []byte(signature))
}

func (h *Handler) handle(source, target Endpoint, p *payload) error {
	switch p.Event {
	case "task.deleted":
		return h.delete(source, target, p)
	case "task.created", "task.status_changed", "task.priority_changed", "task.title_changed",
		"task.description_changed", "task.due_date_changed", "task.comment_created":
	default:
		return nil
	}

	m, found, err := h.store.Get(source.Side, p.Task.ID)
	if err != nil {
		return err
	}
	if p.Event == "task.created" {
		if found {
			return nil
		}
		_, err := h.create(source, target, p, deref(p.Data.Description))
		return err
	}
	if !found {
		if m, err = h.create(source, target, p, ""); err != nil {
			return err
		}
	}

	mirrorID := m.ID(target.Side)
	switch p.Event {
	case "task.status_changed":
		return h.sync(m, store.FieldStatus, m.Status, p.Data.NewStatus, func(v string) error {
			return target.Client.UpdateStatus(mirrorID, v)
		})
	case "task.priority_changed":
		return h.sync(m, store.FieldPriority, m.Priority, p.Data.NewPriority, func(v string) error {
			return target.Client.UpdatePriority(mirrorID, v)
		})
	case "task.title_changed":
		return h.sync(m, store.FieldTitle, m.Title, p.Data.NewTitle, func(v string) error {
			return target.Client.UpdateTitle(mirrorID, v)
		})
	case "task.description_changed":
		return h.sync(m, store.FieldDescription, m.Description, deref(p.Data.NewDescription), func(v string) error {
			return target.Client.UpdateDescription(mirrorID, v)
		})
	case "task.due_date_changed":
		return h.sync(m, store.FieldDueDate, m.DueDate, deref(p.Data.NewDueDate), func(v string) error {
			return target.Client.UpdateDueDate(mirrorID, v)
		})
	default:
		return h.comment(m, target, p)
	}
}

func (h *Handler) sync(m store.Mapping, field store.Field, stored, value string, apply func(string) error) error {
	if value == stored {
		return nil
	}
	if err := apply(value); err != nil {
		return err
	}
	return h.store.SetField(m.LocalID, field, value)
}

var kaneoCommentWrapper = regexp.MustCompile(`^\*\*.*?\*\* commented:\n> `)

func (h *Handler) comment(m store.Mapping, target Endpoint, p *payload) error {
	text := kaneoCommentWrapper.ReplaceAllString(p.Data.Comment, "")
	echo, err := h.store.ConsumeComment(m.LocalID, text)
	if err != nil || echo {
		return err
	}
	content := deref(p.Actor.Name) + ": " + text
	if err := h.store.AddComment(m.LocalID, content); err != nil {
		return err
	}
	return target.Client.CreateComment(m.ID(target.Side), content)
}

func (h *Handler) create(source, target Endpoint, p *payload, description string) (store.Mapping, error) {
	priority := defaultPriority
	if p.Task.Priority != nil {
		priority = *p.Task.Priority
	}
	status := deref(p.Task.Status)
	id, err := target.Client.CreateTask(target.ProjectID, kaneo.NewTask{
		Title:       p.Task.Title,
		Description: description,
		Priority:    priority,
		Status:      status,
	})
	if err != nil {
		return store.Mapping{}, err
	}
	m := store.Mapping{
		Title:       p.Task.Title,
		Status:      status,
		Priority:    priority,
		Description: description,
	}
	m.SetID(source.Side, p.Task.ID)
	m.SetID(target.Side, id)
	return m, h.store.Put(m)
}

func (h *Handler) delete(source, target Endpoint, p *payload) error {
	m, found, err := h.store.Get(source.Side, p.Task.ID)
	if err != nil || !found {
		return err
	}
	if err := target.Client.DeleteTask(m.ID(target.Side)); err != nil {
		return err
	}
	return h.store.Delete(m.LocalID)
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
