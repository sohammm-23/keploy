package variables

import (
	"testing"
	"time"

	"go.keploy.io/server/v3/pkg/models"
)

// TestTwoValues_ClockKindCompressedGap verifies that two clock-kind variables
// recorded apart (e.g., 2s or 1h apart when recorded against a real DB) that
// land in the same second during faster mocked replay are never refused by
// TwoValues / BindAll, while non-clock variables (or a clock variable beside a
// non-clock variable) remain strictly refused.
func TestTwoValues_ClockKindCompressedGap(t *testing.T) {
	t0 := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	const liveSec = "1796205600"

	mkClock := func(name, rec string, offset time.Duration) Binding {
		return Binding{
			Name:     name,
			Value:    liveSec,
			Recorded: rec,
			Mock:     "mock-" + name,
			Place:    "body.cmd.documents.0." + name,
			Clock:    []models.ClockRead{{At: t0.Add(offset), Res: time.Second}},
		}
	}

	t.Run("two clock-kind bindings 2s apart share live second in replay", func(t *testing.T) {
		createdAt := mkClock("createdAt", "1796200000", 0)
		auditedAt := mkClock("auditedAt", "1796200002", 2*time.Second)
		if TwoValues(createdAt, auditedAt) {
			t.Fatalf("TwoValues(createdAt, auditedAt 2s apart) = true; want false")
		}
		var tb Table
		tb.Start(nil)
		if _, _, _, ok := tb.BindAll(tb.Gen(), []Binding{createdAt}); !ok {
			t.Fatal("failed to bind createdAt")
		}
		if bad, with, _, ok := tb.BindAll(tb.Gen(), []Binding{auditedAt}); !ok {
			t.Fatalf("BindAll refused auditedAt (recorded 2s after createdAt) when replay compressed gap: bad=%+v with=%+v", bad, with)
		}
	})

	t.Run("two clock-kind bindings 1h apart share live second in replay", func(t *testing.T) {
		createdAt := mkClock("createdAt", "1796200000", 0)
		expiresAt := mkClock("expiresAt", "1796203600", time.Hour)
		if TwoValues(createdAt, expiresAt) {
			t.Fatalf("TwoValues(createdAt, expiresAt 1h apart) = true; want false")
		}
		var tb Table
		tb.Start(nil)
		if _, _, _, ok := tb.BindAll(tb.Gen(), []Binding{createdAt, expiresAt}); !ok {
			t.Fatal("BindAll refused two clock-kind bindings recorded 1h apart")
		}
	})

	t.Run("ClockForm binding beside Clock binding is never refused", func(t *testing.T) {
		fromReq := Binding{Name: "reqTs", Value: liveSec, Recorded: "1796200000", Mock: "test case t1", Place: "request body.ts", ClockForm: "number 9999999999"}
		auditedAt := mkClock("auditedAt", "1796200005", 5*time.Second)
		if TwoValues(fromReq, auditedAt) || TwoValues(auditedAt, fromReq) {
			t.Fatal("ClockForm beside Clock must not collide")
		}
	})

	t.Run("clock-kind beside non-clock variable stays strictly refused", func(t *testing.T) {
		createdAt := mkClock("createdAt", "1796200000", 0)
		nonClock := Binding{Name: "orderCount", Value: liveSec, Recorded: "1796200002", Mock: "mock-order", Place: "body.count"}
		if !TwoValues(createdAt, nonClock) || !TwoValues(nonClock, createdAt) {
			t.Fatal("FALSE GREEN: clock-kind beside non-clock variable must remain refused")
		}
	})

	t.Run("two non-clock variables sharing live value stay strictly refused", func(t *testing.T) {
		a := Binding{Name: "idA", Value: liveSec, Recorded: "1796200000", Mock: "mock-a", Place: "body.a"}
		b := Binding{Name: "idB", Value: liveSec, Recorded: "1796200002", Mock: "mock-b", Place: "body.b"}
		if !TwoValues(a, b) {
			t.Fatal("FALSE GREEN: two non-clock variables sharing live value must remain refused")
		}
	})
}
