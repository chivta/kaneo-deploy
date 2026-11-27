package webhook

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chivta/kaneo-deploy/relay/internal/kaneo"
	"github.com/chivta/kaneo-deploy/relay/internal/store"
)

const (
	testSecret = "s3cret"
	testAPIKey = "key"
)

type apiCall struct {
	method, path, body string
}

func sign(body string) string {
	mac := hmac.New(sha256.New, []byte(testSecret))
	mac.Write([]byte(body))
	return hex.EncodeToString(mac.Sum(nil))
}

func TestRelay(t *testing.T) {
	const created = `{"event":"task.created","task":{"id":"src1","title":"T","status":"to-do","priority":"high","url":"http://src/t/src1"},"actor":{"name":"Ann"},"data":{"description":"desc"}}`
	const statusChanged = `{"event":"task.status_changed","task":{"id":"src1","title":"T","status":"done","priority":"high","url":"http://src/t/src1"},"actor":{"name":"Ann"},"data":{"newStatus":"done"}}`
	const deleted = `{"event":"task.deleted","task":{"id":"src1","title":"T"},"actor":{"name":"Ann"},"data":{}}`

	tests := []struct {
		name      string
		mapped    bool
		body      string
		signature string
		wantCode  int
		wantCalls []apiCall
		wantMap   bool
	}{
		{
			name:      "bad signature",
			body:      created,
			signature: "deadbeef",
			wantCode:  http.StatusUnauthorized,
		},
		{
			name:     "create",
			body:     created,
			wantCode: http.StatusOK,
			wantCalls: []apiCall{
				{"POST", "/task/proj1", `{"title":"T","description":"desc\n\nSource: http://src/t/src1","priority":"high","status":"to-do"}`},
			},
			wantMap: true,
		},
		{
			name:     "update for unmapped task backfills",
			body:     statusChanged,
			wantCode: http.StatusOK,
			wantCalls: []apiCall{
				{"POST", "/task/proj1", `{"title":"T","description":"Source: http://src/t/src1","priority":"high","status":"done"}`},
				{"PUT", "/task/status/mirror1", `{"status":"done"}`},
			},
			wantMap: true,
		},
		{
			name:     "update for mapped task",
			mapped:   true,
			body:     statusChanged,
			wantCode: http.StatusOK,
			wantCalls: []apiCall{
				{"PUT", "/task/status/mirror1", `{"status":"done"}`},
			},
			wantMap: true,
		},
		{
			name:     "delete",
			mapped:   true,
			body:     deleted,
			wantCode: http.StatusOK,
			wantCalls: []apiCall{
				{"DELETE", "/task/mirror1", ""},
			},
		},
		{
			name:     "ignored event",
			body:     `{"event":"task.assignee_changed","task":{"id":"src1"}}`,
			wantCode: http.StatusOK,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var calls []apiCall
			api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				if r.Header.Get("Authorization") != "Bearer "+testAPIKey {
					t.Errorf("missing bearer auth on %s %s", r.Method, r.URL.Path)
				}
				calls = append(calls, apiCall{r.Method, r.URL.Path, string(raw)})
				w.Write([]byte(`{"id":"mirror1"}`))
			}))
			defer api.Close()

			st, err := store.Open(filepath.Join(t.TempDir(), "relay.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			if tt.mapped {
				if err := st.Put("src1", "mirror1"); err != nil {
					t.Fatal(err)
				}
			}

			srv := httptest.NewServer(New(testSecret, kaneo.New(api.URL, testAPIKey), st).Routes())
			defer srv.Close()

			signature := tt.signature
			if signature == "" {
				signature = sign(tt.body)
			}
			req, _ := http.NewRequest("POST", srv.URL+"/relay/proj1", strings.NewReader(tt.body))
			req.Header.Set(signatureHeader, signature)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()

			if resp.StatusCode != tt.wantCode {
				t.Errorf("status = %d, want %d", resp.StatusCode, tt.wantCode)
			}
			if len(calls) != len(tt.wantCalls) {
				t.Fatalf("calls = %v, want %v", calls, tt.wantCalls)
			}
			for i, want := range tt.wantCalls {
				if calls[i] != want {
					t.Errorf("call %d = %v, want %v", i, calls[i], want)
				}
			}
			_, found, _ := st.Get("src1")
			if found != tt.wantMap {
				t.Errorf("mapping present = %v, want %v", found, tt.wantMap)
			}
		})
	}
}
