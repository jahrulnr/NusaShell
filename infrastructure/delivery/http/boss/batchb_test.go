package boss

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"

	appboss "github.com/jahrulnr/nusashell/application/boss"
	"github.com/jahrulnr/nusashell/infrastructure/config"
	repoboss "github.com/jahrulnr/nusashell/infrastructure/repository/boss"
	"github.com/jahrulnr/nusashell/infrastructure/service/watch"
)

func TestBossOffGatesEventAndHeartbeatRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	app := appboss.New(appboss.Deps{
		Watchers: repoboss.NewWatchers(filepath.Join(t.TempDir(), "watchers.json")), Probe: watch.New(),
		Settings: func() (config.BossConfig, error) {
			return config.BossConfig{Enabled: "off", Heartbeat: "off"}, nil
		},
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	app.Start(ctx)
	r := gin.New()
	Register(r.Group("/api"), app)
	srv := httptest.NewServer(r)
	defer srv.Close()

	raw := watcherRequest(t, srv, http.MethodPost, "/api/boss/events", `{"key":"x","source":"test","severity":"urgent","title":"x"}`, http.StatusConflict)
	watcherProblem(t, raw, "invalid_argument", "NusaBoss is off")
	raw = watcherRequest(t, srv, http.MethodPost, "/api/boss/heartbeat", `{}`, http.StatusConflict)
	watcherProblem(t, raw, "invalid_argument", "NusaBoss is off")
	raw = watcherRequest(t, srv, http.MethodGet, "/api/boss", "", http.StatusOK)
	var st struct {
		Enabled bool `json:"enabled"`
	}
	if err := json.Unmarshal(raw, &st); err != nil || st.Enabled {
		t.Fatalf("status enabled = %+v err %v", st, err)
	}
}
