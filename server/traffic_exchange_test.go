package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Autumn-27/artex/traffic"
)

func TestGetTrafficExchangeIncludesIDAndTS(t *testing.T) {
	tr, err := traffic.Open(t.TempDir(), ":0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tr.Close() })

	const wantID = "1700000000-0001"
	const wantTS int64 = 1700000123
	if _, err := tr.DB().Exec(`INSERT INTO exchanges(id,ts,host,method,url_template,url,status,content_type,req_len,resp_len,path) VALUES(?,?,'api.example.com','GET','/ping','http://api.example.com/ping',200,'application/json',0,11,'')`, wantID, wantTS); err != nil {
		t.Fatal(err)
	}
	if _, err := tr.DB().Exec(`INSERT INTO exchange_bodies(id,req_head,resp_head,req_body,resp_body) VALUES(?,'GET /ping HTTP/1.1\nHost: api.example.com\n','HTTP 200\nContent-Type: application/json\n',?,?)`, wantID, []byte{}, []byte(`{"ok":true}`)); err != nil {
		t.Fatal(err)
	}

	s := &Server{m: &Manager{traffic: tr}}
	req := httptest.NewRequest(http.MethodGet, "/api/traffic/exchange?id="+wantID, nil)
	w := httptest.NewRecorder()
	s.getTrafficExchange(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	var got struct {
		ID   string `json:"id"`
		TS   int64  `json:"ts"`
		Req  string `json:"req"`
		Resp string `json:"resp"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.ID != wantID || got.TS != wantTS {
		t.Fatalf("got id=%q ts=%d, want id=%q ts=%d", got.ID, got.TS, wantID, wantTS)
	}
	if got.Req == "" || got.Resp == "" {
		t.Fatalf("expected non-empty req/resp, got req=%q resp=%q", got.Req, got.Resp)
	}
}
