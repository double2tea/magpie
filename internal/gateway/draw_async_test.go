package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yetone/magpie/internal/provider"
)

func TestImageTaskRightAPIAndSynchronous(t *testing.T) {
	fresh(t)
	var submits, polls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer key" {
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/v1/images/generations":
			submits.Add(1)
			var req map[string]any
			json.NewDecoder(r.Body).Decode(&req)
			if req["async"] != true || req["model"] != "gpt-image-2" {
				t.Errorf("submitted %#v", req)
			}
			if req["prompt"] == "sync" {
				io.WriteString(w, `{"data":[{"url":"https://example.com/sync.png"}]}`)
			} else {
				io.WriteString(w, `{"task_id":"t1","status":"processing"}`)
			}
		case "/v1/tasks/t1":
			if polls.Add(1) == 1 {
				io.WriteString(w, `{"task_id":"t1","status":"processing"}`)
			} else {
				io.WriteString(w, `{"data":[{"url":"https://example.com/async.png"}]}`)
			}
		default:
			w.WriteHeader(404)
		}
	}))
	defer up.Close()
	p := provider.Provider{ID: "taskrelay", Name: "Task relay", Chat: up.URL + "/v1", Key: "key", Models: []string{"gpt-image-2"}, ImageTask: &provider.ImageTask{IDPath: "task_id", ResultURL: "tasks/{id}", StartField: "async", Interval: 1}}
	if err := provider.Save(p); err != nil {
		t.Fatal(err)
	}
	s := New()
	for _, tc := range []struct{ prompt, suffix string }{{"async", "/async.png"}, {"sync", "/sync.png"}} {
		t.Run(tc.prompt, func(t *testing.T) {
			code, _, raw := postImages(t, s, "/v1/images/generations", "application/json", fmt.Sprintf(`{"model":"taskrelay/gpt-image-2","prompt":%q}`, tc.prompt))
			if code != 200 || !strings.Contains(raw, tc.suffix) {
				t.Fatalf("code %d: %s", code, raw)
			}
		})
	}
	if submits.Load() != 2 || polls.Load() != 2 {
		t.Fatalf("submits=%d polls=%d", submits.Load(), polls.Load())
	}
}

func TestImageTaskCancelledWhilePolling(t *testing.T) {
	fresh(t)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/images/generations" {
			io.WriteString(w, `{"task_id":"t1"}`)
		} else {
			t.Error("polled after cancellation")
		}
	}))
	defer up.Close()
	p := provider.Provider{ID: "queue", Chat: up.URL + "/v1", Key: "key", ImageTask: &provider.ImageTask{IDPath: "task_id", ResultURL: "tasks/{id}", Interval: 1}}
	if err := provider.Save(p); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	body, _, err := New().send(ctx, p, up.URL+"/v1/images/generations", "application/json", []byte(`{"prompt":"cat"}`), true)
	if err != nil {
		t.Fatal(err)
	}
	_, code, err := New().awaitImageTask(ctx, p, up.URL+"/v1", body)
	if code != 504 || err == nil {
		t.Fatalf("code %d: %v", code, err)
	}
}

func TestImageTaskSynchronousMappedResult(t *testing.T) {
	fresh(t)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"images":[{"url":"https://example.com/sync.png"}]}`)
	}))
	defer up.Close()
	p := provider.Provider{ID: "queue", Chat: up.URL + "/v1", Key: "key", Models: []string{"gpt-image-2"}, ImageTask: &provider.ImageTask{IDPath: "task_id", ResultURL: "tasks/{id}", ResultPath: "images"}}
	if err := provider.Save(p); err != nil {
		t.Fatal(err)
	}
	code, _, raw := postImages(t, New(), "/v1/images/generations", "application/json", `{"model":"queue/gpt-image-2","prompt":"cat"}`)
	if code != 200 || !strings.Contains(raw, "/sync.png") {
		t.Fatalf("code %d: %s", code, raw)
	}
}

func TestImageTaskRejectsForeignURLAndRedirect(t *testing.T) {
	for _, redirect := range []bool{false, true} {
		t.Run(fmt.Sprint("redirect=", redirect), func(t *testing.T) {
			fresh(t)
			var leaked atomic.Int32
			foreign := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "" {
					leaked.Add(1)
				}
			}))
			defer foreign.Close()
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v1/images/generations":
					if redirect {
						io.WriteString(w, `{"task_id":"t1","status_url":"/v1/tasks/t1"}`)
					} else {
						fmt.Fprintf(w, `{"task_id":"t1","status_url":%q}`, foreign.URL+"/task")
					}
				case "/v1/tasks/t1":
					http.Redirect(w, r, foreign.URL+"/task", http.StatusTemporaryRedirect)
				}
			}))
			defer up.Close()
			p := provider.Provider{ID: "taskrelay", Chat: up.URL + "/v1", Key: "key", Models: []string{"image"}, ImageTask: &provider.ImageTask{IDPath: "task_id", StatusURL: "$.status_url", Interval: 1}}
			if err := provider.Save(p); err != nil {
				t.Fatal(err)
			}
			code, _, raw := postImages(t, New(), "/v1/images/generations", "application/json", `{"model":"taskrelay/image","prompt":"cat"}`)
			if code < 400 || leaked.Load() != 0 {
				t.Fatalf("code %d, foreign auth %d: %s", code, leaked.Load(), raw)
			}
		})
	}
}

func TestImageTaskNestedRelayResponse(t *testing.T) {
	fresh(t)
	var submits, polls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer key" {
			t.Errorf("lost provider key on %s", r.URL.Path)
		}
		switch r.URL.Path {
		case "/v1/images/generations":
			submits.Add(1)
			var req map[string]any
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error(err)
			}
			if req["model"] != "gpt-image-2" || req["prompt"] != "a cat" {
				t.Errorf("submitted %#v", req)
			}
			io.WriteString(w, `{"job":{"id":"j42"}}`)
		case "/v1/jobs/j42":
			if polls.Add(1) == 1 {
				io.WriteString(w, `{"state":"queued"}`)
			} else {
				io.WriteString(w, `{"state":"completed","output":{"images":[{"asset":{"url":"https://example.com/nested.png"}}]}}`)
			}
		default:
			w.WriteHeader(404)
		}
	}))
	defer up.Close()
	p := provider.Provider{ID: "nestedrelay", Chat: up.URL + "/v1", Key: "key", Models: []string{"gpt-image-2"}, ImageTask: &provider.ImageTask{IDPath: "job.id", ResultURL: "jobs/{id}", StatusPath: "state", ResultPath: "output.images", ImagePath: "asset.url", Interval: 1}}
	if err := provider.Save(p); err != nil {
		t.Fatal(err)
	}
	code, _, raw := postImages(t, New(), "/v1/images/generations", "application/json", `{"model":"nestedrelay/gpt-image-2","prompt":"a cat"}`)
	if code != 200 || !strings.Contains(raw, "/nested.png") || submits.Load() != 1 || polls.Load() != 2 {
		t.Fatalf("code %d, submits %d, polls %d: %s", code, submits.Load(), polls.Load(), raw)
	}
}

func TestImageTaskStatusAndResultURLs(t *testing.T) {
	for _, failed := range []bool{false, true} {
		t.Run(fmt.Sprint("failed=", failed), func(t *testing.T) {
			fresh(t)
			var status, result atomic.Int32
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer key" {
					t.Errorf("lost provider key on %s", r.URL.Path)
				}
				switch r.URL.Path {
				case "/v1/images/generations":
					io.WriteString(w, `{"request_id":"t2","status_url":"/v1/jobs/t2/status","response_url":"/v1/jobs/t2"}`)
				case "/v1/jobs/t2/status":
					status.Add(1)
					if failed {
						io.WriteString(w, `{"status":"FAILED","error":{"message":"upstream rejected image"}}`)
					} else {
						io.WriteString(w, `{"status":"COMPLETED"}`)
					}
				case "/v1/jobs/t2":
					result.Add(1)
					io.WriteString(w, `{"images":[{"url":"https://example.com/queued.png"}]}`)
				default:
					w.WriteHeader(404)
				}
			}))
			defer up.Close()
			p := provider.Provider{ID: "queue", Chat: up.URL + "/v1", Key: "key", Models: []string{"gpt-image-2"}, ImageTask: &provider.ImageTask{IDPath: "request_id", StatusURL: "$.status_url", ResultURL: "$.response_url", StatusPath: "status", ResultPath: "images", Interval: 1}}
			if err := provider.Save(p); err != nil {
				t.Fatal(err)
			}
			code, _, raw := postImages(t, New(), "/v1/images/generations", "application/json", `{"model":"queue/gpt-image-2","prompt":"a cat"}`)
			if failed {
				if code != 502 || !strings.Contains(raw, "upstream rejected image") || result.Load() != 0 {
					t.Fatalf("code %d: %s, result calls %d", code, raw, result.Load())
				}
			} else if code != 200 || !strings.Contains(raw, "/queued.png") || result.Load() != 1 {
				t.Fatalf("code %d: %s, result calls %d", code, raw, result.Load())
			}
			if status.Load() != 1 {
				t.Fatalf("status calls %d", status.Load())
			}
		})
	}
}
