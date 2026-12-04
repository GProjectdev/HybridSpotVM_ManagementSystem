package policy

import (
	"testing"
	"time"
)

func TestGroupCheckpointHazardDoesNotMultiplyWorkers(t *testing.T) {
	now := time.Now().UTC()
	cp := CheckpointPolicy{GroupHazard: true, MinIntervalSeconds: 1, MaxIntervalSeconds: 3600, MeasuredCosts: MeasuredCosts{CheckpointSeconds: 10, CopySeconds: 0, ObservedAt: now.Format(time.RFC3339)}}
	risk := RiskSnapshot{Ready: true, LambdaPerHour: .1}
	a, ok, source := CheckpointIntervalDecision(cp, risk, RuntimeSnapshot{}, 1, now)
	b, ok2, _ := CheckpointIntervalDecision(cp, risk, RuntimeSnapshot{}, 4, now)
	if !ok || !ok2 || a != b || source != "synchronous-group-checkpoint-cost-analytic" {
		t.Fatal(a, b, ok, ok2, source)
	}
	cp.GroupHazard = false
	c, _, _ := CheckpointIntervalDecision(cp, risk, RuntimeSnapshot{}, 4, now)
	if c >= b {
		t.Fatal("per-instance independence distinction lost", c, b)
	}
	cp.GroupHazard = true
	risk.LambdaPerHour = .2
	d, _, _ := CheckpointIntervalDecision(cp, risk, RuntimeSnapshot{}, 4, now)
	if d >= b {
		t.Fatal("higher group risk did not shorten interval")
	}
	cp.MeasuredCosts = MeasuredCosts{}
	e, measured, src := CheckpointIntervalDecision(cp, risk, RuntimeSnapshot{}, 4, now)
	if e != 3600 || measured || src != "user-interval-awaiting-checkpoint-measurement" {
		t.Fatal(e, measured, src)
	}
}
func TestIndependentExpiredPricesBlockVMPolicy(t *testing.T) {
	now := time.Now().UTC()
	risk := RiskSnapshot{Ready: true, LambdaPerHour: 0, IndependentPrices: true, PricesReady: true, PriceObservedAt: now.Add(-time.Hour).Format(time.RFC3339), PriceValidUntil: now.Add(-time.Second).Format(time.RFC3339), SpotPricePerHour: .5, OnDemandPricePerHour: 1}
	d := DecideAt(PolicyInput{TargetWorkers: 4}, RuntimeSnapshot{}, risk, now)
	if !d.ProvisioningBlocked || d.Reason != "prices_unavailable_or_expired" {
		t.Fatal(d)
	}
}
