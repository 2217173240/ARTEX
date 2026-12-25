package traffic

import (
	"bytes"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	mproxy "github.com/lqqyt2423/go-mitmproxy/proxy"
)

func TestExchangeIDNoWrapAt10000(t *testing.T) {
	tr, err := Open(t.TempDir(), "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer tr.Close()

	// Verify record() itself uses non-wrapping sequence IDs past 10000.
	tr.seq.Store(10000)
	u, _ := url.Parse("https://nowrap.example/a")
	f := &mproxy.Flow{
		Request:  &mproxy.Request{Method: "GET", Proto: "HTTP/1.1", URL: u, Header: http.Header{}},
		Response: &mproxy.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/plain"}}, Body: []byte("hi")},
	}
	tr.record(f)
	var id string
	if err := tr.DB().QueryRow(`SELECT id FROM exchanges WHERE host='nowrap.example'`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(id, "-000010001") {
		t.Fatalf("record() expected zero-padded monotonic seq 10001, got %q", id)
	}
	if fmt.Sprintf("%d-%09d", 1700000123, 10001) <= fmt.Sprintf("%d-%09d", 1700000123, 9999) {
		t.Fatal("padded exchange IDs failed lexicographic ordering past 9999")
	}
	_ = time.Unix(1700000123, 0)
}

func TestTruncateUTF8FullLenTrimsIncompleteTail(t *testing.T) {
	cases := []struct {
		name string
		in   []byte
		want string
	}{
		{"valid_ascii", []byte("abc"), "abc"},
		{"valid_cjk", []byte("测试"), "测试"},
		{"incomplete_2_of_3", []byte("ab\xe4\xb8"), "ab"},
		{"incomplete_1_of_3", []byte("ab\xe4"), "ab"},
		{"incomplete_3_of_4", []byte("x\xf0\x9f\x98"), "x"},
		{"valid_replacement_char", []byte("x\xef\xbf\xbd"), "x\xef\xbf\xbd"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := truncateUTF8(tc.in, len(tc.in))
			if got != tc.want {
				t.Fatalf("truncateUTF8(%q, len)=%q, want %q", tc.in, got, tc.want)
			}
			if !utf8.ValidString(got) && tc.name != "valid_replacement_char" {
				t.Fatalf("result not valid UTF-8: %q", got)
			}
		})
	}
}

func TestRecoverArchiveHostDeleteStagePreservesMixedCaseHost(t *testing.T) {
	trafficDir := t.TempDir()
	tr, err := Open(trafficDir, "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer tr.Close()

	const mixedHost = "MixedCase.Example"
	insertArchiveRecoveryExchange(t, tr, "mixed-1", mixedHost)
	stage, err := tr.StageDeleteHostsExactForArchive([]string{mixedHost}, 99, 100)
	if err != nil {
		t.Fatal(err)
	}
	simulateTrafficStageProcessExit(t, stage)
	if err := tr.RecoverHostDeleteStages(func(id, taskID int64) (bool, error) {
		return id == 99 && taskID == 100, nil
	}); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := tr.DB().QueryRow(`SELECT count(*) FROM exchanges WHERE host=?`, mixedHost).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("mixed-case host row leaked after archive recovery: count=%d", count)
	}
}

func TestCompositeIndexesAndBlobCacheEviction(t *testing.T) {
	tr := seedBenchTraffic(t, 500, 10)
	planOf := func(q string, args ...any) string {
		rows, err := tr.DB().Query("EXPLAIN QUERY PLAN "+q, args...)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out strings.Builder
		for rows.Next() {
			var id, parent, notused int
			var detail string
			if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
				t.Fatal(err)
			}
			out.WriteString(detail)
			out.WriteByte('\n')
		}
		return out.String()
	}
	checks := []struct {
		name string
		q    string
		args []any
	}{
		{"search_host", `SELECT id FROM exchanges WHERE host=? ORDER BY ts DESC, id DESC LIMIT 50`, []any{"h1.example"}},
		{"page_default", `SELECT id FROM exchanges ORDER BY ts DESC, id DESC LIMIT 50`, nil},
		{"page_resp_len", `SELECT id FROM exchanges ORDER BY resp_len DESC, id DESC LIMIT 50`, nil},
	}
	for _, c := range checks {
		p := planOf(c.q, c.args...)
		if strings.Contains(p, "USE TEMP B-TREE FOR ORDER BY") {
			t.Errorf("%s used temp B-tree for ORDER BY:\n%s", c.name, p)
		}
	}
	if p := planOf(`SELECT host, COUNT(*), MAX(ts) FROM exchanges GROUP BY host ORDER BY MAX(ts) DESC`); !strings.Contains(p, "COVERING INDEX idx_ex_host_ts_id") {
		t.Errorf("hosts did not use covering index idx_ex_host_ts_id:\n%s", p)
	}

	// Blob() reuses verifiedBlobs cache.
	hash := putBenchBlob(t, tr, bytes.Repeat([]byte("z"), 1024))
	before := tr.blobVerifyCnt.Load()
	for i := 0; i < 3; i++ {
		f, _, err := tr.Blob(hash)
		if err != nil {
			t.Fatal(err)
		}
		_ = f.Close()
	}
	if delta := tr.blobVerifyCnt.Load() - before; delta != 1 {
		t.Fatalf("Blob() re-hashed %d times for 3 repeated calls, want 1", delta)
	}

	// Overflow evicts one entry, not the entire cache.
	tmpFile := filepath.Join(t.TempDir(), "x")
	if err := os.WriteFile(tmpFile, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(tmpFile)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < maxVerifiedBlobs+1; i++ {
		tr.markVerifiedBlob(fmt.Sprintf("%064x", i), st)
	}
	tr.verifiedMu.RLock()
	gotLen := len(tr.verifiedBlobs)
	tr.verifiedMu.RUnlock()
	if gotLen != maxVerifiedBlobs {
		t.Fatalf("verifiedBlobs overflow dropped cache to %d entries, want %d", gotLen, maxVerifiedBlobs)
	}
}

func TestDeleteHostsExactChunkedOver500Hosts(t *testing.T) {
	tr, err := Open(t.TempDir(), "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer tr.Close()
	const total = 620
	hosts := make([]string, total)
	tx, err := tr.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < total; i++ {
		h := fmt.Sprintf("chunk-%03d.example", i)
		hosts[i] = h
		if _, err := tx.Exec(`INSERT INTO exchanges(id,ts,host,method,url_template,url,status,content_type,req_len,resp_len,path)
VALUES(?,?,?,?,?,?,?,?,?,?,'')`, fmt.Sprintf("c-%03d", i), 100+i, h, "GET", "/", "https://"+h+"/", 200, "text/plain", 0, 0); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := tx.Exec(`INSERT INTO exchanges(id,ts,host,method,url_template,url,status,content_type,req_len,resp_len,path)
VALUES('keep-1',1,'keep.example','GET','/','https://keep.example/',200,'text/plain',0,0,'')`); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	stage, err := tr.StageDeleteHostsExact(hosts)
	if err != nil {
		t.Fatal(err)
	}
	if stage.Deleted() != total {
		t.Fatalf("staged deleted=%d, want %d", stage.Deleted(), total)
	}
	if err := stage.Commit(); err != nil {
		t.Fatal(err)
	}
	cnt, err := tr.Count()
	if err != nil || cnt != 1 {
		t.Fatalf("remaining count=%d err=%v, want 1", cnt, err)
	}
}
