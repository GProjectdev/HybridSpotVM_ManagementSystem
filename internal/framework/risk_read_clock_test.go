package framework

import (
	"context"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

type riskReadClockClient struct {
	client.Client
	now       *time.Time
	afterRead time.Time
	read      bool
}

func (c *riskReadClockClient) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	err := c.Client.Get(ctx, key, obj, opts...)
	if u, ok := obj.(*unstructured.Unstructured); ok && u.GetKind() == "SpotRiskProfile" && err == nil {
		*c.now = c.afterRead
		c.read = true
	}
	return err
}

// Replay the observed race: reconcile began at .556190894, the collector
// published at .628800, and the risk read completed later in that reconcile.
func TestRiskFreshnessUsesPostReadClockWithoutWeakeningValidation(t *testing.T) {
	for _, scenario := range []string{"refresh-during-read", "expired-during-read", "future-after-read", "not-ready", "wrong-generation"} {
		t.Run(scenario, func(t *testing.T) {
			run, s, cm, risk, _ := cloudPolicyFixture()
			start, _ := time.Parse(time.RFC3339Nano, "2026-11-30T04:24:07.556190894Z")
			observed, _ := time.Parse(time.RFC3339Nano, "2026-11-30T04:24:07.628800Z")
			afterRead := start.Add(150 * time.Millisecond)
			_ = unstructured.SetNestedField(risk.Object, stamp(observed), "status", "observedAt")
			_ = unstructured.SetNestedField(risk.Object, stamp(observed.Add(45*time.Second)), "status", "validUntil")
			switch scenario {
			case "expired-during-read":
				_ = unstructured.SetNestedField(risk.Object, stamp(start.Add(100*time.Millisecond)), "status", "validUntil")
			case "future-after-read":
				_ = unstructured.SetNestedField(risk.Object, stamp(afterRead.Add(time.Nanosecond)), "status", "observedAt")
			case "not-ready":
				_ = unstructured.SetNestedField(risk.Object, false, "status", "ready")
			case "wrong-generation":
				risk.SetGeneration(3)
			}
			current := start
			c := &riskReadClockClient{Client: frameworkClient(run, cm, risk), now: &current, afterRead: afterRead}
			_, receipt, err := initialCloudDecision(context.Background(), c, run, s, func() time.Time {
				if !c.read {
					t.Fatal("clock captured before risk read")
				}
				return current
			})
			if scenario == "refresh-during-read" {
				if err != nil || receipt["observedAt"] != stamp(afterRead) {
					t.Fatal("fresh observation rejected by reconcile-start clock", err, receipt)
				}
				// The same observation with the former reconcile-start timestamp
				// reproduces the rejection that selected the 60-second fallback.
				if _, _, oldErr := initialCloudDecision(context.Background(), c, run, s, func() time.Time { return start }); oldErr == nil {
					t.Fatal("captured timing did not reproduce the original rejection")
				}
			} else if err == nil {
				t.Fatal("invalid evidence accepted", scenario, receipt)
			}
		})
	}
}
