package update

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func serve(t *testing.T, status int, body string) *Checker {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ua := r.Header.Get("User-Agent"); !strings.HasPrefix(ua, "Headlane/") {
			t.Errorf("User-Agent = %q", ua)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return &Checker{Endpoint: srv.URL, Client: srv.Client()}
}

func TestCheckNewer(t *testing.T) {
	c := serve(t, 200, `{"tag_name":"v0.2.0","name":"Headlane 0.2.0",
		"html_url":"https://github.com/arixbit/headlane/releases/tag/v0.2.0"}`)
	res, err := c.Check(context.Background(), "0.1.0")
	if err != nil {
		t.Fatal(err)
	}
	if !res.Newer || res.Latest != "0.2.0" || res.Current != "0.1.0" ||
		!strings.HasSuffix(res.URL, "/v0.2.0") {
		t.Fatalf("result = %+v", res)
	}
}

func TestCheckUpToDateAndOlder(t *testing.T) {
	for _, tag := range []string{"v0.1.0", "v0.0.9"} {
		c := serve(t, 200, `{"tag_name":"`+tag+`"}`)
		res, err := c.Check(context.Background(), "0.1.0")
		if err != nil {
			t.Fatal(err)
		}
		if res.Newer {
			t.Fatalf("%s reported newer than 0.1.0", tag)
		}
		if res.URL == "" { // falls back to the tag page
			t.Fatal("empty URL")
		}
	}
}

func TestCheckErrors(t *testing.T) {
	c := serve(t, 404, `{"message":"Not Found"}`)
	if _, err := c.Check(context.Background(), "0.1.0"); err == nil ||
		!strings.Contains(err.Error(), "no releases") {
		t.Fatalf("404 err = %v", err)
	}
	c = serve(t, 403, `rate limited`)
	if _, err := c.Check(context.Background(), "0.1.0"); err == nil ||
		!strings.Contains(err.Error(), "403") {
		t.Fatalf("403 err = %v", err)
	}
	c = serve(t, 200, `not json`)
	if _, err := c.Check(context.Background(), "0.1.0"); err == nil {
		t.Fatal("bad JSON accepted")
	}
	c = serve(t, 200, `{"tag_name":"nightly"}`)
	if _, err := c.Check(context.Background(), "0.1.0"); err == nil {
		t.Fatal("non-version tag accepted")
	}
}
