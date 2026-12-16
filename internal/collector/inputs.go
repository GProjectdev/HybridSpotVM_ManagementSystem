package collector

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"

	"github.com/GProjectdev/HybridSpotVM_ManagementSystem/internal/resource"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	ctrl "sigs.k8s.io/controller-runtime"
)

// Risk and price have independent attempts, expiry and errors. A retry never
// changes the original observation time. Generation changes invalidate both.
func (r *Reconciler) reconcileInputs(ctx context.Context, obj *unstructured.Unstructured) (ctrl.Result, error) {
	now := r.now()
	spec := parseSpec(obj)
	status, _, _ := unstructured.NestedMap(obj.Object, "status")
	if status == nil {
		status = map[string]interface{}{}
	}
	if resource.Int(obj, "status", "observedGeneration") != obj.GetGeneration() {
		status = map[string]interface{}{}
	}
	status["observedGeneration"] = obj.GetGeneration()
	if due(status, "riskLastAttemptAt", spec.Poll, now) {
		status["riskLastAttemptAt"] = resource.Timestamp(now)
		collection, err := r.ensureCollection(ctx, obj)
		if collection != nil {
			status["collection"] = collection
		}
		var risk normalizedRisk
		if err == nil {
			risk, err = r.collect(ctx, obj)
		}
		if err == nil && collection != nil {
			src := risk.Source
			if feed, ok := src["feed"].(map[string]interface{}); ok {
				src = feed
			}
			if src["availabilityDataSHA256"] != collection["dataSHA256"] {
				err = invalidInput("estimator does not reference the validated availability dataset")
			}
		}
		if err != nil {
			status["error"] = sanitizeStatusError(err)
			status["riskLastAttemptSucceeded"] = false
		} else {
			status["riskLastAttemptSucceeded"] = true
			delete(status, "error")
			status["lambdaPerHour"] = risk.LambdaPerHour
			status["observedAt"] = resource.Timestamp(risk.ObservedAt)
			status["validUntil"] = resource.Timestamp(risk.ValidUntil)
			status["source"] = risk.Source
			if resource.String(obj, "spec", "pricing", "source") == "" && risk.SpotPricePerHour != nil && risk.OnDemandPricePerHour != nil {
				status["prices"] = map[string]interface{}{"spotPricePerHour": *risk.SpotPricePerHour, "onDemandPricePerHour": *risk.OnDemandPricePerHour,
					"observedAt": resource.Timestamp(risk.ObservedAt), "validUntil": resource.Timestamp(risk.ValidUntil), "source": "legacy-feed"}
			}
		}
	}
	// Fail closed on failed risk reads, but retain the last evidence for diagnosis.
	riskOK, _ := status["riskLastAttemptSucceeded"].(bool)
	poll := spec.Poll
	if resource.String(obj, "spec", "pricing", "source") == "aws" {
		pp := secondsDuration(obj, 15*time.Minute, "spec", "pricing", "pollSeconds")
		age := secondsDuration(obj, time.Hour, "spec", "pricing", "maxAgeSeconds")
		if pp < poll {
			poll = pp
		}
		prices, ok := status["prices"].(map[string]interface{})
		if !ok {
			prices = map[string]interface{}{}
		}
		if due(prices, "lastAttemptAt", pp, now) {
			prices["lastAttemptAt"] = resource.Timestamp(now)
			target := priceTarget(obj)
			fetch := r.PriceFetcher
			if fetch == nil {
				fetch = r.fetchAWSPrices
			}
			quote, err := fetch(ctx, target, now)
			if err == nil {
				err = quote.validate(target, now)
			}
			if err != nil {
				prices["error"] = sanitizeStatusError(err)
			} else {
				prices = map[string]interface{}{"lastAttemptAt": resource.Timestamp(now), "observedAt": resource.Timestamp(quote.ObservedAt),
					"validUntil": resource.Timestamp(quote.ObservedAt.Add(age)), "spotPricePerHour": quote.Spot, "onDemandPricePerHour": quote.OnDemand,
					"source": "aws-api", "currency": "USD", "unit": "Hrs", "target": toMap(target), "evidence": quote.Evidence}
			}
		}
		prices["ready"] = fresh(prices, r.now()) && sameTarget(prices["target"], priceTarget(obj))
		status["prices"] = prices
	}
	// Collection records timestamps after reconciliation starts. Evaluate at
	// completion, also accounting for time spent fetching prices.
	status["ready"] = riskOK && fresh(status, r.now())
	if err := resource.SetStatus(ctx, r.Client, obj, status); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{RequeueAfter: poll}, nil
}
func due(m map[string]interface{}, key string, interval time.Duration, now time.Time) bool {
	s, _ := m[key].(string)
	t, e := time.Parse(time.RFC3339Nano, s)
	return e != nil || t.After(now) || !now.Before(t.Add(interval))
}
func fresh(m map[string]interface{}, now time.Time) bool {
	a, _ := m["observedAt"].(string)
	b, _ := m["validUntil"].(string)
	at, e := time.Parse(time.RFC3339Nano, a)
	until, f := time.Parse(time.RFC3339Nano, b)
	return e == nil && f == nil && !at.After(now) && now.Before(until)
}
func toMap(v interface{}) map[string]interface{} {
	b, _ := json.Marshal(v)
	m := map[string]interface{}{}
	_ = json.Unmarshal(b, &m)
	return m
}
func identity(v interface{}) string {
	b, _ := json.Marshal(v)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}
func sameTarget(v interface{}, t PriceTarget) bool { return identity(v) == identity(toMap(t)) }
func priceTarget(o *unstructured.Unstructured) PriceTarget {
	return PriceTarget{Provider: resource.String(o, "spec", "provider"), Region: resource.String(o, "spec", "region"), AZ: resource.String(o, "spec", "availabilityZone"), InstanceType: resource.String(o, "spec", "instanceType")}
}
func invalidInput(s string) error { return fmt.Errorf("invalid input: %s", s) }
