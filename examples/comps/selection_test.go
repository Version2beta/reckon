package comps_test

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/Version2beta/reckon"
	"github.com/Version2beta/reckon/examples/comps"
)

func TestSelectionContract(t *testing.T) {
	ctx := context.Background()
	const home = "https://example.test/"
	const offer = "https://example.test/services"
	const other = "https://other.test/"
	inventory := []comps.Candidate{{URL: home, Title: "Home"}, {URL: offer, Title: "Services"}}
	for _, tc := range []struct {
		name                            string
		explicit, response              []comps.Page
		requested, ceiling, calls, want int
	}{
		{"explicit", []comps.Page{{URL: home, Reason: "Positioning"}}, nil, 1, 1, 0, 1},
		{"explicit empty", []comps.Page{}, nil, 0, 2, 0, 0},
		{"requested", nil, []comps.Page{{URL: home, Reason: "Positioning"}, {URL: offer, Reason: "Offer"}}, 2, 2, 1, 2},
		{"variable", nil, []comps.Page{{URL: offer, Reason: "Offer"}}, 0, 2, 1, 1},
		{"over requested", nil, nil, 2, 1, 0, 0},
		{"over ceiling", nil, []comps.Page{{URL: home, Reason: "Positioning"}, {URL: offer, Reason: "Offer"}}, 0, 1, 1, 0},
		{"wrong count", nil, []comps.Page{{URL: home, Reason: "Positioning"}}, 2, 2, 1, 0},
		{"outside inventory", nil, []comps.Page{{URL: other, Reason: "Offer"}}, 1, 2, 1, 0},
		{"duplicate", nil, []comps.Page{{URL: home, Reason: "Positioning"}, {URL: home, Reason: "Offer"}}, 2, 2, 1, 0},
		{"blank reason", nil, []comps.Page{{URL: home, Reason: " "}}, 1, 2, 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			m := reckon.ModelFunc(func(_ context.Context, r reckon.Request, _ reckon.Emit) (reckon.Response, error) {
				calls++
				var input struct {
					Candidates         []comps.Candidate
					Requested, Ceiling int
				}
				if err := json.Unmarshal([]byte(r.Context), &input); err != nil || input.Requested != tc.requested || input.Ceiling != tc.ceiling || len(input.Candidates) != 2 || input.Candidates[1].URL != offer {
					t.Fatalf("unexpected selection context: %s", r.Context)
				}
				data, _ := json.Marshal(tc.response)
				return reckon.Response{State: reckon.Complete, Text: fmt.Sprintf(`{"pages":%s}`, data)}, nil
			})
			batch, ev, err := comps.Select(ctx, m, inventory, tc.explicit, tc.requested, tc.ceiling, reckon.Options{})
			if len(batch) != tc.want || calls != tc.calls || len(ev.Attempts) != tc.calls || (err == nil) != (tc.want != 0) {
				t.Fatalf("batch=%+v calls=%d evidence=%+v error=%v", batch, calls, ev, err)
			}
			if len(batch) > 0 {
				b, e := json.Marshal(batch)
				var parsed []map[string]string
				if e != nil || json.Unmarshal(b, &parsed) != nil || len(parsed[0]) != 2 || parsed[0]["url"] == "" || parsed[0]["reason"] == "" {
					t.Fatalf("non-Comps batch: %s %v", b, e)
				}
			}
		})
	}
}
