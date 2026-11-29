// Run against a disposable export of Makeready's Comps module, not its
// working tree. See ../README.md.
package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/Version2beta/reckon"
	"github.com/Version2beta/reckon/examples/comps"
	"makeready/tools/comps/internal/testsite"
)

func TestReckonBatchHandoff(t *testing.T) {
	for _, mode := range []string{"explicit", "requested", "variable", "outside inventory", "over ceiling"} {
		t.Run(mode, func(t *testing.T) {
			w := newWorld(t, testsite.Options{})
			dir := w.initRun("--pages", "2")
			// Comps deterministically builds the inventory; the caller projects just
			// the entries useful to this inference from Comps' discover output.
			d := w.json(0, "discover", "--run", dir)
			home := d["home"].(string)
			promoted := d["promoted"].([]any)[0].(map[string]any)["links"].([]any)
			contact := promoted[0].(map[string]any)["url"].(string)
			inventory := []comps.Candidate{{URL: home, Title: "Home"}, {URL: contact, Title: "Book a consultation"}}
			proposed := []comps.Page{{URL: home, Reason: "Positioning"}, {URL: contact, Reason: "Conversion"}}
			var explicit []comps.Page
			requested, ceiling, wantCalls := 0, 2, 1
			switch mode {
			case "explicit":
				explicit = proposed[:1]
				proposed = explicit
				wantCalls = 0
			case "requested":
				requested = 2
			case "variable":
				proposed = proposed[1:]
			case "outside inventory":
				proposed[0].URL = "https://elsewhere.test/"
			case "over ceiling":
				ceiling = 1
			}
			calls := 0
			m := reckon.ModelFunc(func(_ context.Context, r reckon.Request, _ reckon.Emit) (reckon.Response, error) {
				calls++
				var input struct {
					Candidates         []comps.Candidate
					Requested, Ceiling int
				}
				if err := json.Unmarshal([]byte(r.Context), &input); err != nil || len(input.Candidates) != 2 || input.Candidates[1].URL != contact || input.Requested != requested || input.Ceiling != ceiling {
					t.Fatalf("unexpected context: %s", r.Context)
				}
				raw, err := json.Marshal(proposed)
				return reckon.Response{State: reckon.Complete, Text: fmt.Sprintf(`{"pages":%s}`, raw)}, err
			})
			before := len(w.site.Requests())
			batch, _, err := comps.Select(context.Background(), m, inventory, explicit, requested, ceiling, reckon.Options{})
			if calls != wantCalls || len(w.site.Requests()) != before {
				t.Fatalf("model calls=%d; selection fetched pages", calls)
			}
			path := filepath.Join(dir, "evidence", "selection.json")
			if mode == "outside inventory" || mode == "over ceiling" {
				if err == nil || len(batch) != 0 {
					t.Fatalf("unvalidated batch: %v %v", batch, err)
				}
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Fatalf("selection unexpectedly written: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			data, err := json.Marshal(batch)
			if err != nil {
				t.Fatal(err)
			}
			w.Env.Stdin = bytes.NewReader(data)
			out := w.json(0, "select", "--run", dir, "--from", "-")
			if out["count"] != float64(len(proposed)) || out["limit"] != 2.0 || out["complete"] != true {
				t.Fatalf("unexpected Comps outcome: %v", out)
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var saved struct{ Pages []comps.Page }
			if err := json.Unmarshal(raw, &saved); err != nil || len(saved.Pages) != len(proposed) {
				t.Fatalf("unexpected persisted selection: %s (%v)", raw, err)
			}
			for i, page := range saved.Pages {
				if page != proposed[i] {
					t.Fatalf("page %d: got %+v want %+v", i, page, proposed[i])
				}
			}
			if mode == "requested" {
				// Even when bypassing the selector, the Comps budget owns collection.
				w.Env.Stdin = bytes.NewBufferString(fmt.Sprintf(`[{"url":%q,"reason":"offer"}]`, w.site.URL+"/services"))
				out := w.json(1, "select", "--run", dir, "--from", "-")
				failure := out["results"].([]any)[0].(map[string]any)["error"].(map[string]any)
				if failure["code"] != "budget_exhausted" || w.site.Count("/services") != 0 {
					t.Fatalf("Comps exceeded page budget: %v", out)
				}
			}
		})
	}
}
