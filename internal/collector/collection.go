package collector

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/GProjectdev/HybridSpotVM_ManagementSystem/internal/resource"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// PUT is idempotent across retries and controller restarts. The service selects
// an operator-configured dataset; callers cannot submit commands or AWS settings.
func (r *Reconciler) ensureCollection(ctx context.Context, o *unstructured.Unstructured) (map[string]interface{}, error) {
	endpoint := resource.String(o, "spec", "collection", "endpoint")
	if endpoint == "" {
		return nil, nil
	}
	dataset := resource.String(o, "spec", "collection", "datasetKey")
	minimum := resource.Int(o, "spec", "collection", "minSamples")
	history := resource.Int(o, "spec", "collection", "minHistorySeconds")
	if o.GetUID() == "" || dataset == "" || minimum < 2 || history < 1 {
		return nil, invalidInput("collection identity/history requirements")
	}
	target := priceTarget(o)
	if err := target.validate(); err != nil {
		return nil, err
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, invalidInput("collection endpoint must be HTTPS without credentials/query")
	}
	payload := map[string]interface{}{"datasetKey": dataset, "target": toMap(target), "minSamples": minimum, "minHistorySeconds": history,
		"requestUID": string(o.GetUID()), "generation": o.GetGeneration()}
	key := identity(payload)
	u.Path = u.Path + "/v1/collections/" + key
	b, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, u.String(), bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	ref := credentialRef{Name: resource.String(o, "spec", "collection", "credentialSecretRef", "name"), Key: resource.String(o, "spec", "collection", "credentialSecretRef", "key")}
	if ref.Key == "" {
		ref.Key = "token"
	}
	token, err := r.bearerToken(ctx, o.GetNamespace(), ref)
	if err != nil {
		return nil, err
	}
	if token == "" {
		return nil, invalidInput("collection credential is required")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := r.httpClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("collection service transport failure")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 && resp.StatusCode != 202 {
		return nil, fmt.Errorf("collection service HTTP %d", resp.StatusCode)
	}
	raw, err := readLimited(resp.Body, maxResponseBytes)
	if err != nil {
		return nil, err
	}
	var result struct {
		RequestID      string      `json:"requestId"`
		DatasetKey     string      `json:"datasetKey"`
		Phase          string      `json:"phase"`
		Target         PriceTarget `json:"target"`
		ValidSamples   int64       `json:"validSamples"`
		HistorySeconds int64       `json:"historySeconds"`
		LatestSampleAt string      `json:"latestSampleAt"`
		Definition     string      `json:"definition"`
		DataSHA256     string      `json:"dataSHA256"`
	}
	if json.Unmarshal(raw, &result) != nil || result.RequestID == "" || result.DatasetKey != dataset || result.Target != target {
		return nil, invalidInput("collection response identity")
	}
	evidence := toMap(result)
	if result.Phase != "Ready" {
		return evidence, fmt.Errorf("collection %s: awaiting validated history", result.Phase)
	}
	at, err := time.Parse(time.RFC3339Nano, result.LatestSampleAt)
	age := secondsDuration(o, time.Hour, "spec", "collection", "maxSampleAgeSeconds")
	if err != nil || at.After(r.now()) || r.now().Sub(at) > age || result.ValidSamples < minimum || result.HistorySeconds < history || len(result.DataSHA256) != 64 || result.Definition != "strict-single-pool-instant-probe-count-not-natural-preemption" {
		return evidence, invalidInput("collection lacks fresh, sufficient, valid observations")
	}
	// Readiness of data is NOT readiness of a risk estimate. collect() must still
	// validate the independent estimator feed, timestamps and provenance.
	return evidence, nil
}
