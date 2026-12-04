package member

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/GProjectdev/HybridSpotVM_ManagementSystem/internal/resource"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
)

type RuntimeObservation struct {
	CheckpointProgress   *CheckpointProgressObservation `json:"checkpointProgress,omitempty"`
	Completion           *CompletionObservation         `json:"completion,omitempty"`
	GlobalStep           int64                          `json:"globalStep"`
	CheckpointID         string                         `json:"checkpointID"`
	Rank                 int64                          `json:"rank"`
	WorldSize            int64                          `json:"worldSize"`
	ObservedAt           string                         `json:"observedAt"`
	State                string                         `json:"state"`
	IterationTimeSeconds *float64                       `json:"iterationTimeSeconds,omitempty"`
	IterationMeasurement *IterationMeasurement          `json:"iterationMeasurement,omitempty"`
	WorkerSession        string                         `json:"workerSession,omitempty"`
	SurvivorResume       map[string]interface{}         `json:"survivorResume,omitempty"`
}
type CompletionObservation struct {
	PodUID     string `json:"podUID"`
	NodeName   string `json:"nodeName"`
	ExitCode   *int32 `json:"exitCode"`
	FinishedAt string `json:"finishedAt"`
}
type RuntimeReconciler struct {
	client.Client
	HTTP *http.Client
}

func (r *RuntimeReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	o := resource.Object("TrainingRuntime")
	if err := r.Get(ctx, req.NamespacedName, o); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !o.GetDeletionTimestamp().IsZero() {
		return ctrl.Result{}, nil
	}
	status := map[string]interface{}{"observedGeneration": o.GetGeneration(), "observedAt": resource.Timestamp(time.Now()), "readyRanks": int64(0), "phase": "Collecting"}
	if err := recordRuntimeOrigin(o, status); err != nil {
		status["phase"], status["message"] = "Unavailable", err.Error()
		return ctrl.Result{RequeueAfter: 5 * time.Second}, resource.SetStatus(ctx, r.Client, o, status)
	}
	collectErr := r.collect(ctx, o.GetNamespace(), resource.String(o, "spec", "workloadRef", "name"), resource.String(o, "spec", "workloadRef", "uid"), resource.Int(o, "spec", "expectedWorldSize"), resource.Int(o, "spec", "port"), status)
	if collectErr != nil {
		status["phase"] = "Unavailable"
		status["message"] = collectErr.Error()
		retainUnavailableCheckpointProgress(o, status)
		status["readyRanks"] = int64(0)
		// Identity remains useful for fencing, but must never imply healthy ranks.
		if _, captured := status["sourcePods"]; !captured && resource.String(o, "status", "sourceWorldUID") == resource.String(o, "spec", "workloadRef", "uid") {
			if previous, ok, _ := unstructured.NestedSlice(o.Object, "status", "sourcePods"); ok {
				status["sourcePods"] = previous
				status["sourceWorldUID"] = resource.String(o, "status", "sourceWorldUID")
			}
		}
	} else {
		previous, _, _ := unstructured.NestedSlice(o.Object, "status", "pods")
		attachPreviousObservations(status["pods"].([]interface{}), previous)
		retainCheckpointProgress(o, status)
	}
	if err := resource.SetStatus(ctx, r.Client, o, status); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{RequeueAfter: 5 * time.Second}, nil
}

func attachPreviousObservations(current, previous []interface{}) {
	byName := map[string]map[string]interface{}{}
	for _, raw := range previous {
		if p, ok := raw.(map[string]interface{}); ok {
			name, _ := p["name"].(string)
			byName[name] = p
		}
	}
	for _, raw := range current {
		p := raw.(map[string]interface{})
		name, _ := p["name"].(string)
		old := byName[name]
		if old == nil || p["uid"] != old["uid"] || p["rank"] != old["rank"] || p["checkpointID"] != old["checkpointID"] || p["workerSession"] != old["workerSession"] {
			continue
		}
		at, e1 := time.Parse(time.RFC3339Nano, p["observedAt"].(string))
		oldStamp, _ := old["observedAt"].(string)
		oldAt, e2 := time.Parse(time.RFC3339Nano, oldStamp)
		oldStep, ok := old["globalStep"].(int64)
		if e1 != nil || e2 != nil || !ok || oldStep < 0 || p["globalStep"].(int64) < oldStep {
			continue
		}
		if at.After(oldAt) {
			p["previousGlobalStep"] = oldStep
			p["previousObservedAt"] = oldStamp
		} else if at.Equal(oldAt) {
			step, hasStep := old["previousGlobalStep"].(int64)
			stamp, hasStamp := old["previousObservedAt"].(string)
			if hasStep && hasStamp {
				p["previousGlobalStep"], p["previousObservedAt"] = step, stamp
			}
		}
	}
}
func (r *RuntimeReconciler) collect(ctx context.Context, ns, name, originUID string, expected, port int64, status map[string]interface{}) error {
	if expected < 1 || name == "" || originUID == "" {
		return fmt.Errorf("workload identity and positive expectedWorldSize required")
	}
	sts := &appsv1.StatefulSet{}
	if err := r.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, sts); err != nil {
		return err
	}
	// Karmada and Member UIDs differ; an explicit origin label binds the telemetry.
	if sts.Labels["training.dcnlab.com/workload-uid"] != originUID {
		return fmt.Errorf("workload origin UID label mismatch")
	}
	sel, err := metav1.LabelSelectorAsSelector(sts.Spec.Selector)
	if err != nil {
		return err
	}
	pods := &corev1.PodList{}
	if err = r.List(ctx, pods, client.InNamespace(ns), client.MatchingLabelsSelector{Selector: sel}); err != nil {
		return err
	}
	if identities := sourcePodIdentities(sts, pods, expected); identities != nil {
		status["sourcePods"] = identities
		status["sourceWorldUID"] = originUID
	}
	if port == 0 {
		port = 8298
	}
	if port < 1 || port > 65535 {
		return fmt.Errorf("invalid runtime port")
	}
	seen := map[int64]bool{}
	samples := []interface{}{}
	timings := []RuntimeObservation{}
	progress := []CheckpointProgressObservation{}
	var minStep int64
	var checkpoint string
	completedRanks := int64(0)
	pausedRanks := int64(0)
	h := r.HTTP
	if h == nil {
		h = &http.Client{Timeout: 3 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	for _, pod := range pods.Items {
		owner := metav1.GetControllerOf(&pod)
		if owner == nil || owner.UID != sts.UID || pod.DeletionTimestamp != nil {
			continue
		}
		if pod.Status.Phase != corev1.PodRunning || net.ParseIP(pod.Status.PodIP) == nil {
			return fmt.Errorf("pod %s not running", pod.Name)
		}
		endpoint := "http://" + net.JoinHostPort(pod.Status.PodIP, strconv.FormatInt(port, 10)) + "/runtime"
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return err
		}
		resp, err := h.Do(req)
		if err != nil {
			return fmt.Errorf("pod %s runtime: %w", pod.Name, err)
		}
		b, readErr := io.ReadAll(io.LimitReader(resp.Body, 65537))
		resp.Body.Close()
		if readErr != nil {
			return readErr
		}
		if resp.StatusCode != 200 || len(b) > 65536 {
			if len(b) > 65536 {
				return fmt.Errorf("pod %s runtime response exceeds 64KiB", pod.Name)
			}
			var detail struct {
				Error string `json:"error"`
			}
			_ = json.Unmarshal(b, &detail)
			return fmt.Errorf("pod %s runtime HTTP %d: %.512s", pod.Name, resp.StatusCode, detail.Error)
		}
		var sample RuntimeObservation
		if err = json.Unmarshal(b, &sample); err != nil {
			return err
		}
		stamp, err := time.Parse(time.RFC3339Nano, sample.ObservedAt)
		if err != nil || time.Since(stamp) > 30*time.Second || time.Until(stamp) > 5*time.Second {
			return fmt.Errorf("pod %s stale runtime sample", pod.Name)
		}
		// A launcher/worker registry can exist while a large model is still
		// initializing. Do not expose it as checkpoint-ready before an update.
		if sample.GlobalStep == 0 {
			return fmt.Errorf("pod %s has not completed its first optimizer update", pod.Name)
		}
		if (sample.State != "Running" && sample.State != "Completed" && sample.State != "CheckpointReady") || sample.WorldSize != expected || sample.Rank < 0 || sample.Rank >= expected || sample.GlobalStep < 0 || seen[sample.Rank] {
			return fmt.Errorf("pod %s invalid rank membership", pod.Name)
		}
		if sample.State == "CheckpointReady" {
			pausedRanks++
		}
		if sample.State == "Completed" {
			proof := sample.Completion
			if proof == nil || proof.ExitCode == nil || *proof.ExitCode != 0 || proof.PodUID != string(pod.UID) || proof.NodeName != pod.Spec.NodeName || proof.NodeName == "" {
				return fmt.Errorf("pod %s missing successful completion identity", pod.Name)
			}
			finished, e := time.Parse(time.RFC3339Nano, proof.FinishedAt)
			if e != nil || finished.After(stamp) || (!pod.CreationTimestamp.IsZero() && finished.Before(pod.CreationTimestamp.Time)) {
				return fmt.Errorf("pod %s invalid completion timestamp", pod.Name)
			}
			completedRanks++
		}
		effectiveCheckpoint := sample.CheckpointID
		if receipt := sample.SurvivorResume; receipt != nil {
			at, err := time.Parse(time.RFC3339Nano, fmt.Sprint(receipt["resumedAt"]))
			rank, ok := receipt["rank"].(float64)
			if err != nil || at.After(stamp) || receipt["podUID"] != string(pod.UID) || receipt["nodeName"] != pod.Spec.NodeName || !ok || rank != float64(sample.Rank) {
				return fmt.Errorf("pod %s invalid survivor resume identity or time", pod.Name)
			}
			effectiveCheckpoint, ok = receipt["checkpointID"].(string)
			if !ok || effectiveCheckpoint == "" {
				return fmt.Errorf("pod %s missing survivor resume checkpoint", pod.Name)
			}
		}
		if len(samples) == 0 {
			minStep = sample.GlobalStep
			checkpoint = effectiveCheckpoint
		} else {
			if sample.GlobalStep < minStep {
				minStep = sample.GlobalStep
			}
			if checkpoint != effectiveCheckpoint {
				return fmt.Errorf("ranks report different checkpoints")
			}
		}
		seen[sample.Rank] = true
		if validCheckpointProgress(sample, effectiveCheckpoint, pod, time.Now()) {
			progress = append(progress, *sample.CheckpointProgress)
		}
		entry := map[string]interface{}{"name": pod.Name, "uid": string(pod.UID), "rank": sample.Rank, "nodeName": pod.Spec.NodeName, "globalStep": sample.GlobalStep, "checkpointID": sample.CheckpointID, "observedAt": sample.ObservedAt}
		if sample.SurvivorResume != nil {
			entry["survivorResume"] = sample.SurvivorResume
		}
		entry["workerSession"] = sample.WorkerSession
		entry["state"] = sample.State
		if sample.Completion != nil && sample.State == "Completed" {
			entry["completion"] = map[string]interface{}{"podUID": sample.Completion.PodUID, "nodeName": sample.Completion.NodeName, "exitCode": int64(0), "finishedAt": sample.Completion.FinishedAt}
		}
		if validIterationMeasurement(sample, time.Now()) {
			entry["iterationMeasurement"] = sample.IterationMeasurement.status()
		}
		timings = append(timings, sample)
		samples = append(samples, entry)
	}
	if int64(len(samples)) != expected {
		return fmt.Errorf("expected %d ranks, observed %d", expected, len(samples))
	}
	status["pods"] = samples
	status["readyRanks"] = expected - completedRanks
	status["completedRanks"] = completedRanks
	status["worldSize"] = expected
	status["globalStep"] = minStep
	status["checkpointID"] = checkpoint
	status["phase"] = "Running"
	if completedRanks == expected {
		status["phase"] = "Completed"
	} else if completedRanks > 0 {
		status["phase"] = "Completing"
	}
	status["workloadUID"] = originUID
	status["memberWorkloadUID"] = string(sts.UID)
	if pausedRanks > 0 {
		status["phase"], status["readyRanks"] = "Checkpointing", int64(0)
		if pausedRanks == expected && checkpoint != "" {
			aligned := true
			identities := map[string]interface{}{}
			for _, sample := range timings {
				if sample.GlobalStep != minStep {
					aligned = false
				}
			}
			for _, raw := range samples {
				v := raw.(map[string]interface{})
				identities[v["name"].(string)] = v["uid"]
			}
			if aligned {
				status["checkpointProgress"] = map[string]interface{}{"checkpointID": checkpoint, "commonStep": minStep, "worldSize": expected, "workloadUID": originUID, "memberWorkloadUID": string(sts.UID), "pods": identities, "observedAt": time.Now().UTC().Format(time.RFC3339Nano)}
			}
		}
	}
	aggregateCheckpointProgress(status, progress, expected)
	aggregateIterationTiming(status, timings, time.Now())
	return nil
}

func sourcePodIdentities(sts *appsv1.StatefulSet, pods *corev1.PodList, expected int64) []interface{} {
	byRank := map[int64]interface{}{}
	for i := range pods.Items {
		pod := &pods.Items[i]
		owner := metav1.GetControllerOf(pod)
		if owner == nil || owner.UID != sts.UID {
			continue
		}
		rank, err := strconv.ParseInt(strings.TrimPrefix(pod.Name, sts.Name+"-"), 10, 64)
		if err != nil || rank < 0 || rank >= expected || pod.Name != fmt.Sprintf("%s-%d", sts.Name, rank) || pod.UID == "" || pod.Spec.NodeName == "" || byRank[rank] != nil {
			return nil
		}
		byRank[rank] = map[string]interface{}{"name": pod.Name, "uid": string(pod.UID), "nodeName": pod.Spec.NodeName, "rank": rank}
	}
	if int64(len(byRank)) != expected {
		return nil
	}
	out := make([]interface{}, 0, expected)
	for rank := int64(0); rank < expected; rank++ {
		out = append(out, byRank[rank])
	}
	return out
}
func SetupRuntime(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).Named("training-runtime").WithEventFilter(predicate.GenerationChangedPredicate{}).For(resource.Object("TrainingRuntime")).Complete(&RuntimeReconciler{Client: mgr.GetClient()})
}

// Kubernetes generations are local to each API server. Preserve the member
// observedGeneration and separately attest the Karmada template identity.
func recordRuntimeOrigin(o *unstructured.Unstructured, status map[string]interface{}) error {
	a := o.GetAnnotations()
	uid, generation := a["resourcetemplate.karmada.io/uid"], a["resourcetemplate.karmada.io/generation"]
	if uid == "" && generation == "" {
		return nil
	}
	n, err := strconv.ParseInt(generation, 10, 64)
	if uid == "" || err != nil || n < 1 {
		return fmt.Errorf("invalid Karmada runtime template identity")
	}
	status["observedTemplateUID"], status["observedTemplateGeneration"] = uid, n
	return nil
}
