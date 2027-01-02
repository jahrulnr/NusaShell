package appconversation

import (
	"net/http"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	appcombo "github.com/jahrulnr/nusashell/application/combo"
	"github.com/jahrulnr/nusashell/infrastructure/domain/aggregate"
	"github.com/jahrulnr/nusashell/infrastructure/domain/enum"
	"github.com/jahrulnr/nusashell/infrastructure/domain/valueobject"
	apperror "github.com/jahrulnr/nusashell/infrastructure/error"
	repocombo "github.com/jahrulnr/nusashell/infrastructure/repository/combo"
	"github.com/jahrulnr/nusashell/infrastructure/repository/store"
	"github.com/jahrulnr/nusashell/migration"
)

// A utility task on a combo asks the next model when one fails, each within a
// time limit of its own, and the usage is counted on the one that answered.
func TestRunTextOnACombo(t *testing.T) {
	busy := func(h *atomic.Int32) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			h.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusPaymentRequired)
			_, _ = w.Write([]byte(`{"error":{"message":"insufficient credits"}}`))
		}
	}
	for name, tc := range map[string]struct {
		first  func(*atomic.Int32, <-chan struct{}) http.HandlerFunc
		second func(*atomic.Int32) http.HandlerFunc
		limit  bool
		code   string
	}{
		"out of quota": {first: func(h *atomic.Int32, _ <-chan struct{}) http.HandlerFunc { return busy(h) },
			second: func(h *atomic.Int32) http.HandlerFunc { return finishHandler("stop", h) }},
		"too slow": {limit: true, first: func(h *atomic.Int32, release <-chan struct{}) http.HandlerFunc {
			stall := stallHandler(release)
			return func(w http.ResponseWriter, r *http.Request) { h.Add(1); stall(w, r) }
		}, second: func(h *atomic.Int32) http.HandlerFunc { return finishHandler("stop", h) }},
		"nobody answers": {first: func(h *atomic.Int32, _ <-chan struct{}) http.HandlerFunc { return busy(h) }, second: busy, code: appcombo.CodeExhausted},
	} {
		t.Run(name, func(t *testing.T) {
			if tc.limit {
				shortTaskLimit(t)
			}
			var first, second atomic.Int32
			release := make(chan struct{})
			app, calls := guaranteeFixtureHandlers(t, tc.first(&first, release), tc.second(&second))
			t.Cleanup(func() { close(release) })
			db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "app.db"), migration.Files)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { db.Close() })
			combos := repocombo.New(db)
			WithCombos(appcombo.NewCatalog(combos, app.depsSnapshot().Providers, nil))(app)
			c, err := aggregate.NewCombo("combo_u", "Small jobs", time.Now())
			if err != nil {
				t.Fatal(err)
			}
			var members []valueobject.FusionSide
			for provider, model := range map[string]string{"gw1": "m1", "gw2": "m2"} {
				b, err := valueobject.NewHarnessBinding(provider, model)
				if err != nil {
					t.Fatal(err)
				}
				side, err := valueobject.NewFusionSide(b, "", nil)
				if err != nil {
					t.Fatal(err)
				}
				if provider == "gw1" {
					members = append([]valueobject.FusionSide{side}, members...)
				} else {
					members = append(members, side)
				}
			}
			if err := c.SetMembers(members); err != nil {
				t.Fatal(err)
			}
			if err := combos.Save(t.Context(), c, time.Time{}); err != nil {
				t.Fatal(err)
			}
			app.UseUtility(func() UtilityRole { return UtilityRole{Provider: valueobject.ComboProviderID, Model: "combo_u"} })

			answer, err := app.RunText(t.Context(), textCallFor(enum.TextTaskCommitMessage, TextTarget{}))
			if first.Load() == 0 || second.Load() == 0 {
				t.Fatalf("calls: %d to the first model, %d to the second", first.Load(), second.Load())
			}
			if tc.code != "" {
				if ae := apperror.As(err); ae.Code() != tc.code || ae.StatusCode() != 503 {
					t.Fatalf("err = %v, want %s", err, tc.code)
				}
				return
			}
			if err != nil || answer.Text != "pong" || answer.Model != "m2" {
				t.Fatalf("answer = %+v, %v; want m2's", answer, err)
			}
			rows := calls.recorded()
			if last := rows[len(rows)-1]; last.RuntimeID != "gw2" || last.Model != "m2" || last.Input+last.Output != 15 {
				t.Fatalf("usage row = %+v, want it on gw2/m2", last)
			}
		})
	}
}
