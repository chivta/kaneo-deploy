package webhook

import (
	"log"

	"github.com/chivta/kaneo-deploy/relay/internal/kaneo"
	"github.com/chivta/kaneo-deploy/relay/internal/store"
)

type syncField struct {
	field  store.Field
	task   func(kaneo.Task) string
	stored func(store.Mapping) string
	apply  func(*kaneo.Client, string, string) error
}

var syncFields = []syncField{
	{store.FieldTitle, func(t kaneo.Task) string { return t.Title }, func(m store.Mapping) string { return m.Title }, (*kaneo.Client).UpdateTitle},
	{store.FieldStatus, func(t kaneo.Task) string { return t.Status }, func(m store.Mapping) string { return m.Status }, (*kaneo.Client).UpdateStatus},
	{store.FieldPriority, func(t kaneo.Task) string { return t.Priority }, func(m store.Mapping) string { return m.Priority }, (*kaneo.Client).UpdatePriority},
	{store.FieldDescription, func(t kaneo.Task) string { return t.Description }, func(m store.Mapping) string { return m.Description }, (*kaneo.Client).UpdateDescription},
	{store.FieldDueDate, func(t kaneo.Task) string { return t.DueDate }, func(m store.Mapping) string { return m.DueDate }, (*kaneo.Client).UpdateDueDate},
}

type syncStats struct {
	created, linked, updated, deleted int
}

func (h *Handler) Sync() {
	h.mu.Lock()
	defer h.mu.Unlock()

	localTasks, err := h.local.Client.ListTasks(h.local.ProjectID)
	if err != nil {
		log.Printf("startup sync: list local: %v", err)
		return
	}
	remoteTasks, err := h.remote.Client.ListTasks(h.remote.ProjectID)
	if err != nil {
		log.Printf("startup sync: list remote: %v", err)
		return
	}
	mappings, err := h.store.List()
	if err != nil {
		log.Printf("startup sync: list mappings: %v", err)
		return
	}

	local := indexTasks(localTasks)
	remote := indexTasks(remoteTasks)
	var stats syncStats
	for _, m := range mappings {
		h.syncMapped(m, local, remote, &stats)
	}
	h.syncUnmapped(localTasks, remoteTasks, local, remote, &stats)

	log.Printf("startup sync: created %d, linked %d, updated %d, deleted %d",
		stats.created, stats.linked, stats.updated, stats.deleted)
}

func indexTasks(tasks []kaneo.Task) map[string]kaneo.Task {
	out := make(map[string]kaneo.Task, len(tasks))
	for _, t := range tasks {
		out[t.ID] = t
	}
	return out
}

func (h *Handler) syncMapped(m store.Mapping, local, remote map[string]kaneo.Task, stats *syncStats) {
	l, localFound := local[m.LocalID]
	r, remoteFound := remote[m.RemoteID]
	delete(local, m.LocalID)
	delete(remote, m.RemoteID)

	var err error
	switch {
	case !localFound && !remoteFound:
		err = h.store.Delete(m.LocalID)
	case !localFound:
		err = h.deleteMirror(h.remote, m)
		stats.deleted++
	case !remoteFound:
		err = h.deleteMirror(h.local, m)
		stats.deleted++
	default:
		var changed bool
		changed, err = h.reconcile(m, l, r)
		if changed {
			stats.updated++
		}
	}
	if err != nil {
		log.Printf("startup sync: mapping %s/%s: %v", m.LocalID, m.RemoteID, err)
	}
}

func (h *Handler) deleteMirror(target Endpoint, m store.Mapping) error {
	if err := target.Client.DeleteTask(m.ID(target.Side)); err != nil {
		return err
	}
	return h.store.Delete(m.LocalID)
}

func (h *Handler) reconcile(m store.Mapping, l, r kaneo.Task) (bool, error) {
	changed := false
	for _, f := range syncFields {
		stored, lv, rv := f.stored(m), f.task(l), f.task(r)
		var value string
		switch {
		case rv != stored:
			value = rv
			if lv != rv {
				if err := f.apply(h.local.Client, l.ID, rv); err != nil {
					return changed, err
				}
				changed = true
			}
		case lv != stored:
			value = lv
			if err := f.apply(h.remote.Client, r.ID, lv); err != nil {
				return changed, err
			}
			changed = true
		default:
			continue
		}
		if err := h.store.SetField(m.LocalID, f.field, value); err != nil {
			return changed, err
		}
	}
	return changed, nil
}

func (h *Handler) syncUnmapped(localTasks, remoteTasks []kaneo.Task, local, remote map[string]kaneo.Task, stats *syncStats) {
	localByTitle := make(map[string][]kaneo.Task)
	for _, t := range localTasks {
		if _, unmapped := local[t.ID]; unmapped {
			localByTitle[t.Title] = append(localByTitle[t.Title], t)
		}
	}

	for _, r := range remoteTasks {
		if _, unmapped := remote[r.ID]; !unmapped {
			continue
		}
		var err error
		if candidates := localByTitle[r.Title]; len(candidates) > 0 {
			l := candidates[0]
			localByTitle[r.Title] = candidates[1:]
			delete(local, l.ID)
			err = h.link(l, r)
			stats.linked++
		} else {
			err = h.mirror(h.local, h.remote, r)
			stats.created++
		}
		if err != nil {
			log.Printf("startup sync: remote task %s: %v", r.ID, err)
		}
	}

	for _, l := range localTasks {
		if _, unmapped := local[l.ID]; !unmapped {
			continue
		}
		if err := h.mirror(h.remote, h.local, l); err != nil {
			log.Printf("startup sync: local task %s: %v", l.ID, err)
		}
		stats.created++
	}
}

func (h *Handler) link(l, r kaneo.Task) error {
	for _, f := range syncFields {
		if f.task(l) != f.task(r) {
			if err := f.apply(h.local.Client, l.ID, f.task(r)); err != nil {
				return err
			}
		}
	}
	return h.store.Put(store.Mapping{
		LocalID:     l.ID,
		RemoteID:    r.ID,
		Title:       r.Title,
		Status:      r.Status,
		Priority:    r.Priority,
		Description: r.Description,
		DueDate:     r.DueDate,
	})
}

func (h *Handler) mirror(target, source Endpoint, t kaneo.Task) error {
	priority := t.Priority
	if priority == "" {
		priority = defaultPriority
	}
	id, err := target.Client.CreateTask(target.ProjectID, kaneo.NewTask{
		Title:       t.Title,
		Description: t.Description,
		Priority:    priority,
		Status:      t.Status,
	})
	if err != nil {
		return err
	}
	m := store.Mapping{
		Title:       t.Title,
		Status:      t.Status,
		Priority:    priority,
		Description: t.Description,
	}
	m.SetID(source.Side, t.ID)
	m.SetID(target.Side, id)
	if err := h.store.Put(m); err != nil {
		return err
	}
	if t.DueDate == "" {
		return nil
	}
	if err := target.Client.UpdateDueDate(id, t.DueDate); err != nil {
		return err
	}
	return h.store.SetField(m.LocalID, store.FieldDueDate, t.DueDate)
}
