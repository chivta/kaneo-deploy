package webhook

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chivta/kaneo-deploy/relay/internal/kaneo"
	"github.com/chivta/kaneo-deploy/relay/internal/store"
)

const (
	localSecret   = "local-secret"
	remoteSecret  = "remote-secret"
	localAPIKey   = "local-key"
	remoteAPIKey  = "remote-key"
	localProject  = "lproj"
	remoteProject = "rproj"
	remoteRoute   = "/relay/remote"
	localRoute    = "/relay/local"
)

type apiCall struct {
	method, path, body string
}

func sign(secret, body string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(body))
	return hex.EncodeToString(mac.Sum(nil))
}

func event(project, name, taskID, status, data string) string {
	return fmt.Sprintf(`{"event":%q,"project":{"id":%q},"task":{"id":%q,"title":"T","status":%q,"priority":"high","url":"http://src/t/%s"},"actor":{"name":"Ann"},"data":%s}`,
		name, project, taskID, status, taskID, data)
}

func TestRelay(t *testing.T) {
	baseMapping := store.Mapping{LocalID: "loc1", RemoteID: "rem1", Title: "T", Status: "to-do", Priority: "high", Description: "old"}

	tests := []struct {
		name        string
		route       string
		mapping     *store.Mapping
		comments    []string
		body        string
		signature   string
		wantCode    int
		wantLocal   []apiCall
		wantRemote  []apiCall
		wantMapping bool
		wantField   func(store.Mapping) string
		wantValue   string
	}{
		{
			name:      "bad signature",
			route:     remoteRoute,
			body:      event(remoteProject, "task.created", "rem1", "to-do", `{"description":"desc"}`),
			signature: "deadbeef",
			wantCode:  http.StatusUnauthorized,
		},
		{
			name:      "remote secret does not sign local endpoint",
			route:     localRoute,
			body:      event(localProject, "task.created", "loc1", "to-do", `{}`),
			signature: sign(remoteSecret, event(localProject, "task.created", "loc1", "to-do", `{}`)),
			wantCode:  http.StatusUnauthorized,
		},
		{
			name:     "remote create writes local",
			route:    remoteRoute,
			body:     event(remoteProject, "task.created", "rem1", "to-do", `{"description":"desc"}`),
			wantCode: http.StatusOK,
			wantLocal: []apiCall{
				{"POST", "/task/lproj", `{"title":"T","description":"desc","priority":"high","status":"to-do"}`},
			},
			wantMapping: true,
		},
		{
			name:     "local create writes remote",
			route:    localRoute,
			body:     event(localProject, "task.created", "loc1", "to-do", `{"description":"desc"}`),
			wantCode: http.StatusOK,
			wantRemote: []apiCall{
				{"POST", "/task/rproj", `{"title":"T","description":"desc","priority":"high","status":"to-do"}`},
			},
			wantMapping: true,
		},
		{
			name:     "other project is ignored",
			route:    remoteRoute,
			body:     event("other", "task.created", "rem1", "to-do", `{}`),
			wantCode: http.StatusOK,
		},
		{
			name:     "update for unmapped task backfills",
			route:    remoteRoute,
			body:     event(remoteProject, "task.status_changed", "rem1", "done", `{"newStatus":"done"}`),
			wantCode: http.StatusOK,
			wantLocal: []apiCall{
				{"POST", "/task/lproj", `{"title":"T","description":"","priority":"high","status":"done"}`},
			},
			wantMapping: true,
		},
		{
			name:     "remote update writes local",
			route:    remoteRoute,
			mapping:  &baseMapping,
			body:     event(remoteProject, "task.status_changed", "rem1", "done", `{"newStatus":"done"}`),
			wantCode: http.StatusOK,
			wantLocal: []apiCall{
				{"PUT", "/task/status/loc1", `{"status":"done"}`},
			},
			wantMapping: true,
			wantField:   func(m store.Mapping) string { return m.Status },
			wantValue:   "done",
		},
		{
			name:     "local update writes remote",
			route:    localRoute,
			mapping:  &baseMapping,
			body:     event(localProject, "task.title_changed", "loc1", "to-do", `{"newTitle":"New"}`),
			wantCode: http.StatusOK,
			wantRemote: []apiCall{
				{"PUT", "/task/title/rem1", `{"title":"New"}`},
			},
			wantMapping: true,
			wantField:   func(m store.Mapping) string { return m.Title },
			wantValue:   "New",
		},
		{
			name:        "update echo is skipped",
			route:       localRoute,
			mapping:     &store.Mapping{LocalID: "loc1", RemoteID: "rem1", Status: "done"},
			body:        event(localProject, "task.status_changed", "loc1", "done", `{"newStatus":"done"}`),
			wantCode:    http.StatusOK,
			wantMapping: true,
		},
		{
			name:        "description echo is skipped",
			route:       localRoute,
			mapping:     &baseMapping,
			body:        event(localProject, "task.description_changed", "loc1", "to-do", `{"newDescription":"old"}`),
			wantCode:    http.StatusOK,
			wantMapping: true,
		},
		{
			name:     "description is copied verbatim",
			route:    remoteRoute,
			mapping:  &baseMapping,
			body:     event(remoteProject, "task.description_changed", "rem1", "to-do", `{"newDescription":"new"}`),
			wantCode: http.StatusOK,
			wantLocal: []apiCall{
				{"PUT", "/task/description/loc1", `{"description":"new"}`},
			},
			wantMapping: true,
			wantField:   func(m store.Mapping) string { return m.Description },
			wantValue:   "new",
		},
		{
			name:        "created with existing mapping is skipped",
			route:       remoteRoute,
			mapping:     &baseMapping,
			body:        event(remoteProject, "task.created", "rem1", "to-do", `{}`),
			wantCode:    http.StatusOK,
			wantMapping: true,
		},
		{
			name:     "comment is relayed and recorded",
			route:    remoteRoute,
			mapping:  &baseMapping,
			body:     event(remoteProject, "task.comment_created", "rem1", "to-do", `{"comment":"**Ann** commented:\n> hi"}`),
			wantCode: http.StatusOK,
			wantLocal: []apiCall{
				{"POST", "/comment/loc1", `{"content":"Ann: hi"}`},
			},
			wantMapping: true,
		},
		{
			name:        "comment echo is skipped",
			route:       localRoute,
			mapping:     &baseMapping,
			comments:    []string{"Ann: hi"},
			body:        event(localProject, "task.comment_created", "loc1", "to-do", `{"comment":"**Bot** commented:\n> Ann: hi"}`),
			wantCode:    http.StatusOK,
			wantMapping: true,
		},
		{
			name:     "remote delete writes local",
			route:    remoteRoute,
			mapping:  &baseMapping,
			body:     event(remoteProject, "task.deleted", "rem1", "to-do", `{}`),
			wantCode: http.StatusOK,
			wantLocal: []apiCall{
				{"DELETE", "/task/loc1", ""},
			},
		},
		{
			name:     "local delete writes remote",
			route:    localRoute,
			mapping:  &baseMapping,
			body:     event(localProject, "task.deleted", "loc1", "to-do", `{}`),
			wantCode: http.StatusOK,
			wantRemote: []apiCall{
				{"DELETE", "/task/rem1", ""},
			},
		},
		{
			name:     "delete echo without mapping is a no-op",
			route:    localRoute,
			body:     event(localProject, "task.deleted", "loc1", "to-do", `{}`),
			wantCode: http.StatusOK,
		},
		{
			name:     "ignored event",
			route:    remoteRoute,
			body:     event(remoteProject, "task.assignee_changed", "rem1", "to-do", `{}`),
			wantCode: http.StatusOK,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var localCalls, remoteCalls []apiCall
			newAPI := func(calls *[]apiCall, key string) *httptest.Server {
				return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					raw, _ := io.ReadAll(r.Body)
					if r.Header.Get("Authorization") != "Bearer "+key {
						t.Errorf("wrong bearer auth on %s %s", r.Method, r.URL.Path)
					}
					*calls = append(*calls, apiCall{r.Method, r.URL.Path, string(raw)})
					w.Write([]byte(`{"id":"mirror1"}`))
				}))
			}
			localAPI := newAPI(&localCalls, localAPIKey)
			defer localAPI.Close()
			remoteAPI := newAPI(&remoteCalls, remoteAPIKey)
			defer remoteAPI.Close()

			st, err := store.Open(filepath.Join(t.TempDir(), "relay.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			if tt.mapping != nil {
				if err := st.Put(*tt.mapping); err != nil {
					t.Fatal(err)
				}
			}
			for _, c := range tt.comments {
				if err := st.AddComment("loc1", c); err != nil {
					t.Fatal(err)
				}
			}

			local := Endpoint{Side: store.Local, Secret: localSecret, ProjectID: localProject, Client: kaneo.New(localAPI.URL, localAPIKey)}
			remote := Endpoint{Side: store.Remote, Secret: remoteSecret, ProjectID: remoteProject, Client: kaneo.New(remoteAPI.URL, remoteAPIKey)}
			srv := httptest.NewServer(New(local, remote, st).Routes())
			defer srv.Close()

			source, secret := store.Remote, remoteSecret
			if tt.route == localRoute {
				source, secret = store.Local, localSecret
			}
			signature := tt.signature
			if signature == "" {
				signature = sign(secret, tt.body)
			}
			req, _ := http.NewRequest("POST", srv.URL+tt.route, strings.NewReader(tt.body))
			req.Header.Set(signatureHeader, signature)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()

			if resp.StatusCode != tt.wantCode {
				t.Errorf("status = %d, want %d", resp.StatusCode, tt.wantCode)
			}
			checkCalls(t, "local", localCalls, tt.wantLocal)
			checkCalls(t, "remote", remoteCalls, tt.wantRemote)

			sourceID := map[store.Side]string{store.Local: "loc1", store.Remote: "rem1"}[source]
			m, found, _ := st.Get(source, sourceID)
			if found != tt.wantMapping {
				t.Errorf("mapping present = %v, want %v", found, tt.wantMapping)
			}
			if tt.wantField != nil && tt.wantField(m) != tt.wantValue {
				t.Errorf("stored value = %q, want %q", tt.wantField(m), tt.wantValue)
			}
		})
	}
}

func TestCommentEchoIsForgotten(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "relay.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.AddComment("loc1", "Ann: hi"); err != nil {
		t.Fatal(err)
	}
	for i, want := range []bool{true, false} {
		got, err := st.ConsumeComment("loc1", "Ann: hi")
		if err != nil || got != want {
			t.Errorf("consume %d = %v, %v; want %v", i, got, err, want)
		}
	}
}

func checkCalls(t *testing.T, side string, got, want []apiCall) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s calls = %v, want %v", side, got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%s call %d = %v, want %v", side, i, got[i], want[i])
		}
	}
}

func TestCreatedEchoWaitsForMapping(t *testing.T) {
	creating := make(chan struct{})
	release := make(chan struct{})
	var remotePosts int32
	localAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(creating)
		<-release
		w.Write([]byte(`{"id":"loc1"}`))
	}))
	defer localAPI.Close()
	remoteAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&remotePosts, 1)
		w.Write([]byte(`{"id":"rem2"}`))
	}))
	defer remoteAPI.Close()

	st, err := store.Open(filepath.Join(t.TempDir(), "relay.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	local := Endpoint{Side: store.Local, Secret: localSecret, ProjectID: localProject, Client: kaneo.New(localAPI.URL, localAPIKey)}
	remote := Endpoint{Side: store.Remote, Secret: remoteSecret, ProjectID: remoteProject, Client: kaneo.New(remoteAPI.URL, remoteAPIKey)}
	srv := httptest.NewServer(New(local, remote, st).Routes())
	defer srv.Close()

	post := func(route, secret, body string) {
		req, _ := http.NewRequest("POST", srv.URL+route, strings.NewReader(body))
		req.Header.Set(signatureHeader, sign(secret, body))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Error(err)
			return
		}
		resp.Body.Close()
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		post(remoteRoute, remoteSecret, event(remoteProject, "task.created", "rem1", "to-do", `{}`))
	}()
	<-creating
	go func() {
		defer wg.Done()
		post(localRoute, localSecret, event(localProject, "task.created", "loc1", "to-do", `{}`))
	}()
	time.Sleep(50 * time.Millisecond)
	close(release)
	wg.Wait()

	if n := atomic.LoadInt32(&remotePosts); n != 0 {
		t.Errorf("echo created %d tasks on remote, want 0", n)
	}
}

type fakeKaneo struct {
	calls  []apiCall
	tasks  []map[string]any
	nextID string
}

func (f *fakeKaneo) server(t *testing.T, key string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if r.Header.Get("Authorization") != "Bearer "+key {
			t.Errorf("wrong bearer auth on %s %s", r.Method, r.URL.Path)
		}
		if r.Method == "GET" {
			todo, archived := []map[string]any{}, []map[string]any{}
			for _, task := range f.tasks {
				if task["status"] == "archived" {
					archived = append(archived, task)
				} else {
					todo = append(todo, task)
				}
			}
			json.NewEncoder(w).Encode(map[string]any{
				"data":       map[string]any{"columns": []any{map[string]any{"tasks": todo}}, "archivedTasks": archived, "plannedTasks": []any{}},
				"pagination": map[string]any{"totalPages": 1},
			})
			return
		}
		f.calls = append(f.calls, apiCall{r.Method, r.URL.Path, string(raw)})
		w.Write([]byte(`{"id":"` + f.nextID + `"}`))
	}))
}

func task(id, title, status, description string) map[string]any {
	return map[string]any{"id": id, "title": title, "status": status, "priority": "high", "description": description, "dueDate": nil}
}

func TestStartupSync(t *testing.T) {
	synced := store.Mapping{LocalID: "loc1", RemoteID: "rem1", Title: "T", Status: "to-do", Priority: "high", Description: "d"}

	tests := []struct {
		name        string
		mapping     *store.Mapping
		local       []map[string]any
		remote      []map[string]any
		wantLocal   []apiCall
		wantRemote  []apiCall
		wantMapping *store.Mapping
	}{
		{
			name:        "in sync does nothing",
			mapping:     &synced,
			local:       []map[string]any{task("loc1", "T", "to-do", "d")},
			remote:      []map[string]any{task("rem1", "T", "to-do", "d")},
			wantMapping: &synced,
		},
		{
			name:    "local change goes to remote",
			mapping: &synced,
			local:   []map[string]any{task("loc1", "T", "done", "d")},
			remote:  []map[string]any{task("rem1", "T", "to-do", "d")},
			wantRemote: []apiCall{
				{"PUT", "/task/status/rem1", `{"status":"done"}`},
			},
			wantMapping: &store.Mapping{LocalID: "loc1", RemoteID: "rem1", Title: "T", Status: "done", Priority: "high", Description: "d"},
		},
		{
			name:    "remote change goes to local",
			mapping: &synced,
			local:   []map[string]any{task("loc1", "T", "to-do", "d")},
			remote:  []map[string]any{task("rem1", "T", "to-do", "new")},
			wantLocal: []apiCall{
				{"PUT", "/task/description/loc1", `{"description":"new"}`},
			},
			wantMapping: &store.Mapping{LocalID: "loc1", RemoteID: "rem1", Title: "T", Status: "to-do", Priority: "high", Description: "new"},
		},
		{
			name:    "both changed remote wins",
			mapping: &synced,
			local:   []map[string]any{task("loc1", "T", "in-progress", "d")},
			remote:  []map[string]any{task("rem1", "T", "done", "d")},
			wantLocal: []apiCall{
				{"PUT", "/task/status/loc1", `{"status":"done"}`},
			},
			wantMapping: &store.Mapping{LocalID: "loc1", RemoteID: "rem1", Title: "T", Status: "done", Priority: "high", Description: "d"},
		},
		{
			name:    "gone on remote deletes local",
			mapping: &synced,
			local:   []map[string]any{task("loc1", "T", "to-do", "d")},
			wantLocal: []apiCall{
				{"DELETE", "/task/loc1", ""},
			},
		},
		{
			name:    "gone on local deletes remote",
			mapping: &synced,
			remote:  []map[string]any{task("rem1", "T", "to-do", "d")},
			wantRemote: []apiCall{
				{"DELETE", "/task/rem1", ""},
			},
		},
		{
			name:  "unmapped local task is created on remote",
			local: []map[string]any{task("loc1", "T", "to-do", "d")},
			wantRemote: []apiCall{
				{"POST", "/task/rproj", `{"title":"T","description":"d","priority":"high","status":"to-do"}`},
			},
			wantMapping: &store.Mapping{LocalID: "loc1", RemoteID: "new1", Title: "T", Status: "to-do", Priority: "high", Description: "d"},
		},
		{
			name:   "unmapped remote task is created on local",
			remote: []map[string]any{task("rem1", "T", "to-do", "d")},
			wantLocal: []apiCall{
				{"POST", "/task/lproj", `{"title":"T","description":"d","priority":"high","status":"to-do"}`},
			},
			wantMapping: &store.Mapping{LocalID: "new1", RemoteID: "rem1", Title: "T", Status: "to-do", Priority: "high", Description: "d"},
		},
		{
			name:   "unmapped tasks with same title are linked and remote wins",
			local:  []map[string]any{task("loc1", "T", "to-do", "old")},
			remote: []map[string]any{task("rem1", "T", "done", "d")},
			wantLocal: []apiCall{
				{"PUT", "/task/status/loc1", `{"status":"done"}`},
				{"PUT", "/task/description/loc1", `{"description":"d"}`},
			},
			wantMapping: &store.Mapping{LocalID: "loc1", RemoteID: "rem1", Title: "T", Status: "done", Priority: "high", Description: "d"},
		},
		{
			name:  "archived tasks are included",
			local: []map[string]any{task("loc1", "T", "archived", "d")},
			wantRemote: []apiCall{
				{"POST", "/task/rproj", `{"title":"T","description":"d","priority":"high","status":"archived"}`},
			},
			wantMapping: &store.Mapping{LocalID: "loc1", RemoteID: "new1", Title: "T", Status: "archived", Priority: "high", Description: "d"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			localFake := &fakeKaneo{tasks: tt.local, nextID: "new1"}
			remoteFake := &fakeKaneo{tasks: tt.remote, nextID: "new1"}
			localAPI := localFake.server(t, localAPIKey)
			defer localAPI.Close()
			remoteAPI := remoteFake.server(t, remoteAPIKey)
			defer remoteAPI.Close()

			st, err := store.Open(filepath.Join(t.TempDir(), "relay.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			if tt.mapping != nil {
				if err := st.Put(*tt.mapping); err != nil {
					t.Fatal(err)
				}
			}

			local := Endpoint{Side: store.Local, ProjectID: localProject, Client: kaneo.New(localAPI.URL, localAPIKey)}
			remote := Endpoint{Side: store.Remote, ProjectID: remoteProject, Client: kaneo.New(remoteAPI.URL, remoteAPIKey)}
			New(local, remote, st).Sync()

			checkCalls(t, "local", localFake.calls, tt.wantLocal)
			checkCalls(t, "remote", remoteFake.calls, tt.wantRemote)

			mappings, err := st.List()
			if err != nil {
				t.Fatal(err)
			}
			if tt.wantMapping == nil {
				if len(mappings) != 0 {
					t.Errorf("mappings = %v, want none", mappings)
				}
				return
			}
			if len(mappings) != 1 || mappings[0] != *tt.wantMapping {
				t.Errorf("mappings = %v, want [%v]", mappings, *tt.wantMapping)
			}
		})
	}
}
