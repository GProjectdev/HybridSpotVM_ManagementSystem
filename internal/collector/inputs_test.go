package collector

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/GProjectdev/HybridSpotVM_ManagementSystem/internal/resource"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func inputFixture() *unstructured.Unstructured {
	o := resource.Object("SpotRiskProfile")
	o.SetName("risk")
	o.SetNamespace("ns")
	o.SetUID("profile-uid")
	o.SetGeneration(1)
	o.Object["spec"] = map[string]interface{}{"provider": "AWS", "region": "ap-northeast-2", "availabilityZone": "ap-northeast-2c", "instanceType": "g5.2xlarge", "staticLambdaPerHour": 0.1, "pollSeconds": int64(30), "pricing": map[string]interface{}{"source": "aws", "pollSeconds": int64(60), "maxAgeSeconds": int64(120)}}
	return o
}
func TestReadinessUsesCompletionTime(t *testing.T) {
	for _, delay := range []time.Duration{0, time.Minute} {
		t.Run(delay.String(), func(t *testing.T) {
			o := inputFixture()
			c := fake.NewClientBuilder().WithStatusSubresource(o).WithObjects(o).Build()
			now := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
			r := &Reconciler{Client: c, Clock: func() time.Time {
				now = now.Add(time.Microsecond)
				return now
			}, PriceFetcher: func(_ context.Context, target PriceTarget, at time.Time) (PriceQuote, error) {
				now = now.Add(delay)
				return PriceQuote{Target: target, Spot: .7, OnDemand: 1.5, ObservedAt: at}, nil
			}}
			ctx := context.Background()
			if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(o)}); err != nil {
				t.Fatal(err)
			}
			if err := c.Get(ctx, client.ObjectKeyFromObject(o), o); err != nil {
				t.Fatal(err)
			}
			if inputBool(o, "status", "ready") != (delay == 0) {
				t.Fatal("wrong completion-time freshness", o.Object)
			}
		})
	}
}
func TestIndependentPriceExpiryRestartAndGeneration(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
	o := inputFixture()
	c := fake.NewClientBuilder().WithStatusSubresource(o).WithObjects(o).Build()
	calls := 0
	fail := false
	fetch := func(_ context.Context, target PriceTarget, at time.Time) (PriceQuote, error) {
		calls++
		if fail {
			return PriceQuote{}, fmt.Errorf("mock unavailable")
		}
		return PriceQuote{Target: target, Spot: .7, OnDemand: 1.5, ObservedAt: at}, nil
	}
	reconcile := func() {
		r := &Reconciler{Client: c, Clock: func() time.Time { return now }, PriceFetcher: fetch}
		if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(o)}); err != nil {
			t.Fatal(err)
		}
		if err := c.Get(ctx, client.ObjectKeyFromObject(o), o); err != nil {
			t.Fatal(err)
		}
	}
	reconcile()
	original := resource.String(o, "status", "prices", "observedAt")
	if calls != 1 || !inputBool(o, "status", "prices", "ready") {
		t.Fatal(o.Object)
	}
	now = now.Add(30 * time.Second)
	reconcile()
	if calls != 1 {
		t.Fatal("risk poll fetched prices")
	}
	fail = true
	now = now.Add(30 * time.Second)
	reconcile()
	if !inputBool(o, "status", "prices", "ready") || resource.String(o, "status", "prices", "observedAt") != original {
		t.Fatal("failed attempt changed valid evidence", o.Object)
	}
	now = now.Add(61 * time.Second)
	reconcile()
	if inputBool(o, "status", "prices", "ready") || !inputBool(o, "status", "ready") {
		t.Fatal("risk/price expiry coupled", o.Object)
	}
	o.SetGeneration(2)
	_ = unstructured.SetNestedField(o.Object, "ap-northeast-2a", "spec", "availabilityZone")
	if err := c.Update(ctx, o); err != nil {
		t.Fatal(err)
	}
	reconcile()
	if resource.String(o, "status", "prices", "observedAt") != "" {
		t.Fatal("old market reused")
	}
}
func TestCollectionStableRequestAndEvidenceBinding(t *testing.T) {
	now := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
	o := inputFixture()
	unstructured.RemoveNestedField(o.Object, "spec", "staticLambdaPerHour")
	ready := false
	hash := strings.Repeat("a", 64)
	seen := map[string]bool{}
	feedCalls := 0
	bind := true
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "PUT" {
			if r.Header.Get("Authorization") != "Bearer test-token" {
				t.Error("missing auth")
			}
			var body map[string]interface{}
			_ = json.NewDecoder(r.Body).Decode(&body)
			id := strings.TrimPrefix(r.URL.Path, "/v1/collections/")
			if id != identity(body) {
				t.Error("unstable request hash")
			}
			seen[id] = true
			phase := "Collecting"
			if ready {
				phase = "Ready"
			}
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"requestId": "job-1", "datasetKey": "seoul", "target": toMap(priceTarget(o)), "phase": phase, "validSamples": 10, "historySeconds": 3600, "latestSampleAt": now.Format(time.RFC3339), "dataSHA256": hash, "definition": "strict-single-pool-instant-probe-count-not-natural-preemption"})
			return
		}
		feedCalls++
		source := map[string]interface{}{}
		if bind {
			source["availabilityDataSHA256"] = hash
		}
		_ = json.NewEncoder(w).Encode(map[string]interface{}{"lambdaPerHour": .1, "observedAt": now.Format(time.RFC3339), "validUntil": now.Add(time.Hour).Format(time.RFC3339), "source": source})
	}))
	defer server.Close()
	_ = unstructured.SetNestedField(o.Object, server.URL+"/feed", "spec", "endpoint")
	_ = unstructured.SetNestedMap(o.Object, map[string]interface{}{"endpoint": server.URL, "datasetKey": "seoul", "minSamples": int64(10), "minHistorySeconds": int64(3600), "credentialSecretRef": map[string]interface{}{"name": "auth"}}, "spec", "collection")
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "auth", Namespace: "ns"}, Data: map[string][]byte{"token": []byte("test-token")}}
	c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(o).WithObjects(o, secret).Build()
	for i := 0; i < 4; i++ {
		if i == 2 {
			ready = true
		}
		if i == 3 {
			bind = false
		}
		r := &Reconciler{Client: c, HTTPClient: server.Client(), Clock: func() time.Time { return now }, PriceFetcher: func(_ context.Context, t PriceTarget, n time.Time) (PriceQuote, error) {
			return PriceQuote{Target: t, ObservedAt: n, Spot: 1, OnDemand: 2}, nil
		}}
		if _, e := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(o)}); e != nil {
			t.Fatal(e)
		}
		_ = c.Get(context.Background(), client.ObjectKeyFromObject(o), o)
		if inputBool(o, "status", "ready") != (i == 2) {
			t.Fatal(i, o.Object)
		}
		if !inputBool(o, "status", "prices", "ready") {
			t.Fatal("collection failure prevented pricing")
		}
		now = now.Add(31 * time.Second)
	}
	if len(seen) != 1 || feedCalls != 2 {
		t.Fatal("duplicate job key or early forecast", seen, feedCalls)
	}
}
func TestPriceParsersRejectWrongProducts(t *testing.T) {
	target := priceTarget(inputFixture())
	now := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
	body := `<DescribeSpotPriceHistoryResponse><requestId>rid</requestId><spotPriceHistorySet><item><availabilityZone>ap-northeast-2c</availabilityZone><instanceType>g5.2xlarge</instanceType><productDescription>Linux/UNIX</productDescription><spotPrice>0.7</spotPrice><timestamp>2026-11-01T00:00:00Z</timestamp></item></spotPriceHistorySet></DescribeSpotPriceHistoryResponse>`
	price, _, _, e := parseSpot([]byte(body), target, now)
	if e != nil || price != .7 {
		t.Fatal(price, e)
	}
	if _, _, _, e = parseSpot([]byte(strings.ReplaceAll(body, "2c", "2a")), target, now); e == nil {
		t.Fatal("wrong AZ accepted")
	}
	product := map[string]interface{}{"product": map[string]interface{}{"sku": "sku", "attributes": map[string]string{"regionCode": target.Region, "instanceType": target.InstanceType, "operatingSystem": "Linux", "tenancy": "Shared", "preInstalledSw": "NA", "capacitystatus": "Used", "operation": "RunInstances"}}, "terms": map[string]interface{}{"OnDemand": map[string]interface{}{"term": map[string]interface{}{"effectiveDate": "2026-01-01T00:00:00Z", "priceDimensions": map[string]interface{}{"d": map[string]interface{}{"unit": "Hrs", "beginRange": "0", "endRange": "Inf", "pricePerUnit": map[string]string{"USD": "1.49"}}}}}}}
	raw, _ := json.Marshal(product)
	p, _, e := parseOnDemand([]string{string(raw)}, target, now)
	if e != nil || p != 1.49 {
		t.Fatal(p, e)
	}
	if _, _, e = parseOnDemand([]string{strings.ReplaceAll(string(raw), "Linux", "Windows")}, target, now); e == nil {
		t.Fatal("wrong OS accepted")
	}
}

func inputBool(o *unstructured.Unstructured, path ...string) bool {
	v, _, _ := unstructured.NestedBool(o.Object, path...)
	return v
}
