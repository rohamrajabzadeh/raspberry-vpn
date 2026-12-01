package speedtest

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// TestRun exercises the real measurement. It hits the network, so it only
// runs when RESBERRY_NET_TEST=1 (kept out of the default `make check`).
func TestRun(t *testing.T) {
	if os.Getenv("RESBERRY_NET_TEST") != "1" {
		t.Skip("set RESBERRY_NET_TEST=1 to run the network speed test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	r, err := Run(ctx, "", Cloudflare, func(s string, p int) { t.Logf("%s %d%%", s, p) })
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("down=%.1f up=%.1f lat=%d jitter=%d", r.DownMbps, r.UpMbps, r.LatencyMs, r.JitterMs)
	if r.DownMbps < 1 {
		t.Errorf("download implausibly low: %.3f Mbps", r.DownMbps)
	}
}

func TestUploadMeasuresBytesActuallySent(t *testing.T) {
	// A server that reads the whole body yields a rate.
	sink := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer sink.Close()
	client, err := httpClient("")
	if err != nil {
		t.Fatal(err)
	}
	if got := measureUpload(context.Background(), client, Target{UploadURL: sink.URL}, nil); got <= 0 {
		t.Errorf("upload to a reading server = %v Mbps, want > 0", got)
	}

	// Nothing listening: no bytes left the machine, so there is no figure.
	// (The old code divided the full payload size by the time to fail.)
	dead := httptest.NewServer(http.NotFoundHandler())
	url := dead.URL
	dead.Close()
	if got := measureUpload(context.Background(), client, Target{UploadURL: url}, nil); got != 0 {
		t.Errorf("upload to a dead server = %v Mbps, want 0", got)
	}
}

func TestCountingReader(t *testing.T) {
	c := &countingReader{r: strings.NewReader("hello world")}
	buf := make([]byte, 4)
	for {
		if _, err := c.Read(buf); err != nil {
			break
		}
	}
	if c.n.Load() != 11 {
		t.Errorf("counted %d bytes, want 11", c.n.Load())
	}
	if c.first.Load() == 0 || c.last.Load() < c.first.Load() {
		t.Errorf("timestamps not recorded: first=%d last=%d", c.first.Load(), c.last.Load())
	}
}

func TestRunUnreachableIsAnError(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close() // nothing listens here any more

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := Run(ctx, "", Target{DownloadURL: url + "/d", LatencyURL: url + "/l"}, nil)
	if err == nil {
		t.Fatal("Run against a dead server returned a result, want an error")
	}
}

func TestForRegion(t *testing.T) {
	if ForRegion("ir").DownloadURL != IranArvan.DownloadURL {
		t.Error(`"ir" should select the in-country mirror`)
	}
	for _, r := range []string{"", "global", "nonsense"} {
		if ForRegion(r).DownloadURL != Cloudflare.DownloadURL {
			t.Errorf("region %q should fall back to Cloudflare", r)
		}
	}
}
