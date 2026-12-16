package policy

import (
	"math"
	"testing"
	"time"
)

func TestDesaiGroupBootstrapAndWorldSize(t *testing.T) {
	now := time.Now().UTC()
	for _, n := range []int64{1, 2, 4, 16} {
		for _, tc := range []struct {
			lambda float64
			spot   bool
		}{{0, true}, {.1, true}, {.23, false}, {1, false}} {
			in := PolicyInput{VMPolicyMethod: DesaiGroupMethod, TargetWorkers: n, Alpha: .8, ForecastSeconds: 3600}
			risk := RiskSnapshot{Ready: true, LambdaPerHour: tc.lambda, SpotPricePerHour: .5, OnDemandPricePerHour: 1}
			d := DecideAt(in, RuntimeSnapshot{}, risk, now)
			want := int64(0)
			if tc.spot {
				want = n
			}
			if d.ProvisioningBlocked || d.SpotWorkers != want || d.OnDemandWorkers != n-want || d.CostEvaluated || d.VMPolicyStage != "ThroughputOnlyBootstrap" || math.Abs(d.DesaiGroup.ThroughputRatio-math.Exp(-tc.lambda)) > 1e-12 {
				t.Fatalf("n=%d lambda=%g: %+v", n, tc.lambda, d)
			}
		}
	}
}

func TestDesaiGroupEconomicsRequiresUsableEvidence(t *testing.T) {
	now := time.Now().UTC()
	in := PolicyInput{VMPolicyMethod: DesaiGroupMethod, TargetWorkers: 4, Alpha: .8, ForecastSeconds: 3600}
	risk := RiskSnapshot{Ready: true, LambdaPerHour: .1, SpotPricePerHour: .5, OnDemandPricePerHour: 1}
	good := GroupEconomics{Ready: true, WastedSeconds: 120, RecoverySeconds: 40000, ObservedAt: now.Format(time.RFC3339Nano), Source: "verified", MaxAgeSeconds: 3600}
	for _, scenario := range []string{"valid", "absent", "source", "stale", "future", "nan", "negative", "zero-recovery"} {
		t.Run(scenario, func(t *testing.T) {
			e := good
			switch scenario {
			case "absent":
				e.Ready = false
			case "source":
				e.Source = ""
			case "stale":
				e.ObservedAt = now.Add(-2 * time.Hour).Format(time.RFC3339Nano)
			case "future":
				e.ObservedAt = now.Add(time.Second).Format(time.RFC3339Nano)
			case "nan":
				e.WastedSeconds = math.NaN()
			case "negative":
				e.WastedSeconds = -1
			case "zero-recovery":
				e.RecoverySeconds = 0
			}
			in.GroupEconomics = e
			d := DecideAt(in, RuntimeSnapshot{}, risk, now)
			if scenario != "valid" {
				if d.CostEvaluated || d.SpotWorkers != 4 {
					t.Fatal(d)
				}
				return
			}
			if !d.CostEvaluated || d.SpotWorkers != 0 || !d.DesaiGroup.CostTriggered || d.DesaiGroup.ThroughputTriggered {
				t.Fatal(d)
			}
			want := 4 * (120*.5 + 40000) / 3600.
			if math.Abs(d.DesaiGroup.GroupLossUSD-want) > 1e-10 || d.DesaiGroup.OnDemandResidenceUSD != 4 {
				t.Fatal(d.DesaiGroup)
			}
		})
	}
}

func TestDesaiGroupFixedOverrideAndRequiredFloor(t *testing.T) {
	in := PolicyInput{VMPolicyMethod: DesaiGroupMethod, TargetWorkers: 4, MinOnDemand: 1, Alpha: .8, ForecastSeconds: 3600}
	risk := RiskSnapshot{Ready: true, SpotPricePerHour: .5, OnDemandPricePerHour: 1}
	d := DecideAt(in, RuntimeSnapshot{}, risk, time.Now())
	if d.OnDemandWorkers != 4 {
		t.Fatal(d)
	}
	fixed := int64(2)
	in.FixedOnDemand = &fixed
	d = DecideAt(in, RuntimeSnapshot{}, risk, time.Now())
	if d.OnDemandWorkers != 2 || d.VMPolicyStage != "StaticCompositionControl" {
		t.Fatal(d)
	}
}

func TestDesaiGroupPriceInputs(t *testing.T) {
	now := time.Now().UTC()
	in := PolicyInput{VMPolicyMethod: DesaiGroupMethod, TargetWorkers: 4, Alpha: .8, ForecastSeconds: 3600}
	for _, tc := range []struct {
		name     string
		spot, od float64
		wantSpot int64
		blocked  bool
	}{
		{"discount", .2, 1, 4, false}, {"equal", 1, 1, 0, false}, {"premium", 1.2, 1, 0, false}, {"missing-spot", 0, 1, 0, true}, {"missing-od", .2, 0, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := DecideAt(in, RuntimeSnapshot{}, RiskSnapshot{Ready: true, LambdaPerHour: .1, SpotPricePerHour: tc.spot, OnDemandPricePerHour: tc.od}, now)
			if d.ProvisioningBlocked != tc.blocked || d.CostEvaluated || (!tc.blocked && (!d.PriceEvaluated || d.SpotWorkers != tc.wantSpot)) {
				t.Fatal(d)
			}
		})
	}
	// Hold risk/recovery constant. Price ratio alone crosses the loss threshold.
	in.GroupEconomics = GroupEconomics{Ready: true, WastedSeconds: 50000, RecoverySeconds: 100, ObservedAt: now.Format(time.RFC3339Nano), Source: "test-verified", MaxAgeSeconds: 3600}
	for _, tc := range []struct {
		spot, od float64
		cost     bool
	}{{.2, 1, false}, {.9, 1, true}, {9, 10, true}, {.9, 5, false}} {
		d := DecideAt(in, RuntimeSnapshot{}, RiskSnapshot{Ready: true, LambdaPerHour: .1, SpotPricePerHour: tc.spot, OnDemandPricePerHour: tc.od}, now)
		if !d.CostEvaluated || d.DesaiGroup.CostTriggered != tc.cost || d.DesaiGroup.ThroughputTriggered || (d.SpotWorkers == 0) != tc.cost {
			t.Fatal(d)
		}
	}
}
