package asc

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"shipipa/internal/desktop"
	"strings"
	"testing"
)

const listFiles = "GET /v1/buildUploads/upload-1/buildUploadFiles?limit=200"
const readFile = "GET /v1/buildUploadFiles/file-2"
const originalUpload = `{"data":[{"id":"upload-1","type":"buildUploads","attributes":{"cfBundleShortVersionString":"1.2.3","cfBundleVersion":"42","platform":"IOS","state":{"state":"AWAITING_UPLOAD"}}}]}`
const metadata = `"fileName":"本地 样例.ipa","fileSize":13,"uti":"com.apple.ipa","assetType":"ASSET","assetDeliveryState":{"state":"AWAITING_UPLOAD"}`
const fileList = `{"data":[{"id":"file-2","type":"buildUploadFiles","attributes":{` + metadata + `}}]}`

var detail = strings.Replace(fileReply, `"attributes":{`, `"type":"buildUploadFiles","attributes":{`+metadata+`,`, 1)
var received = []responseStep{{listPath, 200, originalUpload}, {statusPath, 200, uploadReply}, {listFiles, 200, fileList}, {readFile, 200, detail}}
var afterStart = []responseStep{{create, 201, uploadReply}, {register, 201, fileReply}}
var finished = []responseStep{{commit, 200, committed}, {statusPath, 200, complete}}

func steps(parts ...[]responseStep) []responseStep {
	var out []responseStep
	for _, x := range parts {
		out = append(out, x...)
	}
	return out
}
func runScenario(t *testing.T, dir, intent string, calls []responseStep, alter bool) (Event, error) {
	t.Helper()
	c, f := fixture(t, false, calls...)
	if alter {
		if _, err := f.WriteAt([]byte("!"), 1); err != nil {
			t.Fatal(err)
		}
	}
	var last Event
	err := c.Deliver(t.Context(), f, App{ID: "123"}, "1.2.3", "42", func(v Event) { last = v }, Options{Directory: dir, Intent: intent})
	return last, err
}
func checkRecord(t *testing.T, dir string) receipt {
	t.Helper()
	b, e := os.ReadFile(filepath.Join(dir, runKey(App{ID: "123"}, "1.2.3", "42")+".json"))
	if e != nil {
		t.Fatal(e)
	}
	for _, bad := range []string{"http", "sig=", "Bearer", "storage", "本地", "ipa", "p8", "PRIVATE", "FOO1234567", "eyJ", "/"} {
		if strings.Contains(string(b), bad) {
			t.Fatal("sensitive data in recovery state")
		}
	}
	var rec receipt
	if e = json.Unmarshal(b, &rec); e != nil {
		t.Fatal(e)
	}
	return rec
}
func breakSecond(t *testing.T, dir string) {
	t.Helper()
	v, e := runScenario(t, dir, "start", steps(afterStart, []responseStep{{first, 200, ""}, {second, 0, ""}, {second, 0, ""}, {second, 0, ""}, {second, 0, ""}}), false)
	if e == nil || v.Phase != "send" {
		t.Fatal("unexpected transfer status", e)
	}
	r := checkRecord(t, dir)
	if r.Upload != "upload-1" || r.File != "file-2" || r.Ack != 5 || r.Phase != "transfer" {
		t.Fatalf("not checkpointed: %v", r)
	}
}
func TestResumeAcrossClients(t *testing.T) {
	dir := t.TempDir()
	breakSecond(t, dir)
	v, e := runScenario(t, dir, "check", received, false)
	if e != nil || v.Phase != "pending" || v.Next != "resume" || v.Confirmed != 5 {
		t.Fatal("missing explicit resume", v, e)
	}
	v, e = runScenario(t, dir, "resume", steps(received, []responseStep{{second, 200, ""}}, finished), false)
	if e != nil || v.Phase != "done" || v.Confirmed != 13 || checkRecord(t, dir).Phase != "done" {
		t.Fatal("not complete", v, e)
	}
	// After restart a repeated start can only observe the same completed job.
	v, e = runScenario(t, dir, "start", []responseStep{{listPath, 200, originalUpload}, {statusPath, 200, complete}}, false)
	if e != nil || v.Phase != "done" || !strings.Contains(v.Message, "本次没有发送") {
		t.Fatal("repeated upload", v, e)
	}
}
func TestRecoveryIdentity(t *testing.T) {
	dir := t.TempDir()
	breakSecond(t, dir)
	for _, tc := range []struct {
		name  string
		calls []responseStep
		alter bool
		phase string
	}{
		{"same size different digest", []responseStep{{listPath, 200, originalUpload}, {statusPath, 200, complete}}, true, "existing"},
		{"unknown owner when list down", []responseStep{{listPath, 503, ""}, {listPath, 503, ""}, {listPath, 503, ""}, {statusPath, 200, complete}}, true, "existing"},
		{"no local ACK for remote complete", []responseStep{{listPath, 200, originalUpload}, {statusPath, 200, complete}}, false, "existing"},
		{"file metadata changed", steps(received[:2], []responseStep{{listFiles, 200, strings.Replace(fileList, "13", "12", 1)}}), false, "pending"},
		{"file ID changed", steps(received[:3], []responseStep{{readFile, 200, strings.Replace(detail, "file-2", "file-3", 1)}}), false, "pending"},
		{"file name changed", steps(received[:3], []responseStep{{readFile, 200, strings.Replace(detail, "样例", "其他", 1)}}), false, "pending"},
		{"plan changed", steps(received[:3], []responseStep{{readFile, 200, strings.Replace(detail, `"offset":0`, `"offset":0,"partNumber":3`, 1)}}), false, "pending"},
		{"wrong task", []responseStep{{listPath, 200, originalUpload}, {statusPath, 200, strings.Replace(complete, "upload-1", "unrelated", 1)}}, false, "pending"},
		{"remote processing", []responseStep{{listPath, 200, originalUpload}, {statusPath, 200, processing}}, true, "existing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v, e := runScenario(t, dir, "resume", tc.calls, tc.alter)
			if e != nil || v.Phase != tc.phase || v.Next == "resume" || v.Phase == "existing" && v.Bytes != 0 {
				t.Fatal(v, e)
			}
			if r := checkRecord(t, dir); r.Ack != 5 || r.Phase != "transfer" {
				t.Fatal("unverified result rewrote the checkpoint")
			}
		})
	}
}
func TestAmbiguousWriteBoundaries(t *testing.T) {
	t.Run("lost creation no repeated write", func(t *testing.T) {
		dir := t.TempDir()
		empty := responseStep{listPath, 200, `{"data":[]}`}
		v, e := runScenario(t, dir, "start", []responseStep{{create, 0, ""}, empty}, false)
		if e != nil || v.Next != "check" {
			t.Fatal(v, e)
		}
		v, e = runScenario(t, dir, "start", []responseStep{empty}, false)
		if e != nil || v.Next != "check" {
			t.Fatal(v, e)
		}
		v, e = runScenario(t, dir, "resume", received[:2], false)
		if e != nil || v.Next != "check" || checkRecord(t, dir).Upload != "" {
			t.Fatal(v, e)
		}
	})
	t.Run("lost registration cannot adopt by size", func(t *testing.T) {
		dir := t.TempDir()
		v, e := runScenario(t, dir, "start", []responseStep{{create, 201, uploadReply}, {register, 0, ""}, {listFiles, 200, fileList}}, false)
		if e != nil || v.Next != "check" || checkRecord(t, dir).File != "" {
			t.Fatal(v, e)
		}
		v, e = runScenario(t, dir, "resume", received[:3], false)
		if e != nil || v.Next != "check" || checkRecord(t, dir).File != "" {
			t.Fatal(v, e)
		}
	})
	t.Run("commit ambiguous or rejected", func(t *testing.T) {
		for _, code := range []int{403, 429, 0, 503} {
			dir := t.TempDir()
			replies := steps(afterStart, []responseStep{{first, 200, ""}, {second, 200, ""}, {commit, code, ""}})
			ambiguousResult := code == 0 || code >= 500
			if ambiguousResult {
				replies = append(replies, responseStep{statusPath, 200, uploadReply})
			}
			v, e := runScenario(t, dir, "start", replies, false)
			if ambiguousResult {
				if e != nil || v.Next != "check" || checkRecord(t, dir).Phase != "commit" {
					t.Fatal(v, e)
				}
				v, e = runScenario(t, dir, "resume", received, false)
				if e != nil || v.Next != "check" {
					t.Fatal(v, e)
				}
				v, e = runScenario(t, dir, "check", []responseStep{{listPath, 200, originalUpload}, {statusPath, 200, complete}}, false)
			} else {
				if e == nil || checkRecord(t, dir).Phase != "transfer" {
					t.Fatal(v, e)
				}
				v, e = runScenario(t, dir, "resume", steps(received, finished), false)
			}
			if e != nil || v.Phase != "done" {
				t.Fatal(v, e)
			}
		}
	})
}
func TestNoWritesOnInconsistentResponses(t *testing.T) {
	for _, tc := range []struct {
		name  string
		calls []responseStep
	}{
		{"wrong version", []responseStep{{create, 201, strings.Replace(uploadReply, `"attributes":{`, `"attributes":{"cfBundleVersion":"old",`, 1)}}},
		{"wrong file", []responseStep{{create, 201, uploadReply}, {register, 201, strings.Replace(fileReply, `"attributes":{`, `"attributes":{"fileName":"incorrect.ipa",`, 1)}}},
		{"unknown owner", []responseStep{{listPath, 200, originalUpload}, {statusPath, 200, complete}}},
		{"multiple candidates", []responseStep{{listPath, 200, strings.Replace(originalUpload, `]}`, `,{"type":"buildUploads","id":"other","attributes":{"cfBundleShortVersionString":"1.2.3","cfBundleVersion":"42","platform":"IOS","state":{"state":"PROCESSING"}}}]}`, 1)}}},
		{"incomplete list", []responseStep{{listPath, 200, `{"data":[],"links":{"next":"https://example.invalid/secret"}}`}}},
		{"invalid list", []responseStep{{listPath, 200, `{}`}}},
		{"lookup forbidden", []responseStep{{listPath, 403, ""}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v, e := runScenario(t, t.TempDir(), "start", tc.calls, false)
			if e == nil && v.Phase != "pending" && v.Phase != "existing" {
				t.Fatal("unexpected result", v)
			}
		})
	}
}
func TestCancelBeforeWrite(t *testing.T) {
	for _, stage := range []string{"creating", "registering", "commit"} {
		t.Run(stage, func(t *testing.T) {
			dir := t.TempDir()
			var st []responseStep
			if stage == "registering" {
				st = afterStart[:1]
			}
			if stage == "commit" {
				st = steps(afterStart, []responseStep{{first, 200, ""}, {second, 200, ""}})
			}
			st = append([]responseStep{{listPath, 200, `{"data":[]}`}}, st...)
			c, f := fixture(t, false, st...)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			e := c.Deliver(ctx, f, App{ID: "123"}, "1.2.3", "42", func(v Event) {
				if stage == "creating" && v.Phase == "reserve" && v.UploadID == "" || stage == "registering" && v.Phase == "reserve" && v.UploadID != "" || stage == "commit" && v.Phase == "commit" {
					cancel()
				}
			}, Options{Directory: dir, Intent: "start"})
			if !errors.Is(e, context.Canceled) {
				t.Fatal(e)
			}
			if checkRecord(t, dir).Phase != map[string]string{"creating": "rejected", "registering": "reserved", "commit": "transfer"}[stage] {
				t.Fatal("unsafe cancel phase")
			}
		})
	}
}
func TestJournalAndLock(t *testing.T) {
	dir := t.TempDir()
	key := runKey(App{ID: "123"}, "1.2.3", "42")
	lock, e := desktop.Lock(key)
	if e != nil {
		t.Fatal(e)
	}
	if _, err := runScenario(t, dir, "start", nil, false); err == nil {
		t.Fatal("missing cross-window lock")
	}
	lock()
	j := journal{dir: dir, key: key}
	for _, r := range []receipt{{Phase: "creating", Upload: "bogus"}, {Phase: "registered", File: "foreign"}, {Phase: "transfer", Upload: "../bad", File: "abc"}, {Phase: "commit", Upload: "u", File: "file"}, {Phase: "transfer", Upload: "u", File: "f", Ack: -1}} {
		r.Digest = fingerprint(sampleIPA)
		r.NameHash = fingerprint("x")
		b, _ := json.Marshal(r)
		if e = os.WriteFile(j.name(), b, 0600); e != nil {
			t.Fatal(e)
		}
		if _, err := runScenario(t, dir, "start", nil, false); !errors.Is(err, badRecord) {
			t.Fatal("accepted contradictory record", r.Phase, err)
		}
	}
}

func TestExplicitEmptyReservationAdoption(t *testing.T) {
	emptyFiles := responseStep{listFiles, 200, `{"data":[]}`}
	dir := t.TempDir()
	v, err := runScenario(t, dir, "check", steps(received[:2], []responseStep{emptyFiles}), false)
	if err != nil || v.Next != "adopt" || v.UploadID != "upload-1" || v.Bytes != 0 {
		t.Fatal(v, err)
	}
	if _, err := os.Stat(filepath.Join(dir, runKey(App{ID: "123"}, "1.2.3", "42")+".json")); !os.IsNotExist(err) {
		t.Fatal("read-only check wrote receipt", err)
	}
	c, f := fixture(t, false, steps(steps(received[:2], []responseStep{emptyFiles}), steps(afterStart[1:], steps([]responseStep{{first, 200, ""}, {second, 200, ""}}, finished)))...)
	err = c.Deliver(t.Context(), f, App{ID: "123"}, "1.2.3", "42", func(e Event) { v = e }, Options{Directory: dir, Intent: "adopt", ExpectedUpload: "upload-1"})
	if err != nil || v.Phase != "done" || checkRecord(t, dir).Phase != "done" {
		t.Fatal(v, err)
	}
}
func TestEmptyReservationAdoptionRejectsChanges(t *testing.T) {
	for _, tc := range []struct {
		name, id string
		calls    []responseStep
	}{
		{"wrong ID", "another", received[:1]},
		{"processing", "upload-1", []responseStep{received[0], {statusPath, 200, processing}}},
		{"file exists", "upload-1", steps(received[:2], []responseStep{{listFiles, 200, fileList}})},
		{"incomplete list", "upload-1", steps(received[:2], []responseStep{{listFiles, 200, `{"data":[],"links":{"next":"https://example.invalid"}}`}})},
		{"missing list", "upload-1", []responseStep{received[0], {statusPath, 200, uploadReply}, {listFiles, 200, `{}`}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			c, f := fixture(t, false, tc.calls...)
			var v Event
			err := c.Deliver(t.Context(), f, App{ID: "123"}, "1.2.3", "42", func(e Event) { v = e }, Options{Directory: dir, Intent: "adopt", ExpectedUpload: tc.id})
			if err != nil || v.Next == "adopt" || v.Phase == "done" {
				t.Fatal(v, err)
			}
			if _, err := os.Stat(filepath.Join(dir, runKey(App{ID: "123"}, "1.2.3", "42")+".json")); !os.IsNotExist(err) {
				t.Fatal("unexpected receipt", err)
			}
		})
	}
}
