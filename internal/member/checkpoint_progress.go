package member

import (
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"time"
)

type CheckpointProgressObservation struct {
	CheckpointID string `json:"checkpointID"`
	GlobalStep   *int64 `json:"globalStep"`
	Rank         *int64 `json:"rank"`
	WorldSize    int64  `json:"worldSize"`
	PodName      string `json:"podName"`
	PodUID       string `json:"podUID"`
	NodeName     string `json:"nodeName"`
	SavedAt      string `json:"savedAt"`
	Source       string `json:"source"`
}

func validCheckpointProgress(s RuntimeObservation, checkpoint string, pod corev1.Pod, now time.Time) bool {
	p := s.CheckpointProgress
	if p == nil || checkpoint == "" || p.CheckpointID != checkpoint || p.CheckpointID != s.CheckpointID || p.Source != "immutable-round-artifact-v1" || p.PodName != pod.Name || p.PodUID == "" || p.PodUID != string(pod.UID) || p.NodeName == "" || p.NodeName != pod.Spec.NodeName || p.WorldSize != s.WorldSize || p.Rank == nil || *p.Rank != s.Rank || p.GlobalStep == nil || *p.GlobalStep < 0 || *p.GlobalStep > s.GlobalStep {
		return false
	}
	at, err := time.Parse(time.RFC3339Nano, p.SavedAt)
	observed, observedErr := time.Parse(time.RFC3339Nano, s.ObservedAt)
	return err == nil && observedErr == nil && !at.After(now) && !at.After(observed) && (pod.CreationTimestamp.IsZero() || !at.Before(pod.CreationTimestamp.Time))
}

// Save receipts survive a short pause/resume between polls. They prove the
// application step only; the management controller still checks durable exports.
func aggregateCheckpointProgress(status map[string]interface{}, proofs []CheckpointProgressObservation, expected int64) {
	if expected < 1 || int64(len(proofs)) != expected {
		return
	}
	first := proofs[0]
	ids := map[string]interface{}{}
	ranks := map[int64]bool{}
	var latest time.Time
	for _, p := range proofs {
		if p.GlobalStep == nil || first.GlobalStep == nil || p.Rank == nil || p.CheckpointID != first.CheckpointID || p.WorldSize != expected || *p.GlobalStep != *first.GlobalStep || ranks[*p.Rank] || ids[p.PodName] != nil {
			return
		}
		at, err := time.Parse(time.RFC3339Nano, p.SavedAt)
		if err != nil {
			return
		}
		if at.After(latest) {
			latest = at
		}
		ids[p.PodName], ranks[*p.Rank] = p.PodUID, true
	}
	status["checkpointProgress"] = map[string]interface{}{"source": "immutable-round-artifact-v1", "checkpointID": first.CheckpointID, "commonStep": *first.GlobalStep, "worldSize": expected, "workloadUID": status["workloadUID"], "memberWorkloadUID": status["memberWorkloadUID"], "pods": ids, "observedAt": latest.UTC().Format(time.RFC3339Nano)}
}

// Keep the first paused common-step observation across resume. This is NOT a
// durable checkpoint receipt: management must separately verify all exports.
func retainCheckpointProgress(old *unstructured.Unstructured, status map[string]interface{}) {
	if current, ok := status["checkpointProgress"].(map[string]interface{}); ok && current["source"] == "immutable-round-artifact-v1" {
		return
	}
	prior, found, _ := unstructured.NestedMap(old.Object, "status", "checkpointProgress")
	if !found || prior["workloadUID"] != status["workloadUID"] || prior["memberWorkloadUID"] != status["memberWorkloadUID"] || prior["checkpointID"] != status["checkpointID"] {
		return
	}
	ids, _, _ := unstructured.NestedStringMap(prior, "pods")
	pods, _, _ := unstructured.NestedSlice(status, "pods")
	if len(ids) != len(pods) || len(ids) == 0 {
		return
	}
	for _, raw := range pods {
		v, ok := raw.(map[string]interface{})
		name, _ := v["name"].(string)
		if !ok || name == "" || ids[name] != v["uid"] {
			return
		}
	}
	if current, ok := status["checkpointProgress"].(map[string]interface{}); ok && current["commonStep"] != prior["commonStep"] {
		return
	}
	status["checkpointProgress"] = prior
}

// Preserve historical evidence across a temporary telemetry failure. This does
// not change Unavailable/readyRanks=0. On recovery, the normal path rechecks
// current member and Pod identities before allowing its use.
func retainUnavailableCheckpointProgress(old *unstructured.Unstructured, status map[string]interface{}) {
	prior, found, _ := unstructured.NestedMap(old.Object, "status", "checkpointProgress")
	uid, _, _ := unstructured.NestedString(old.Object, "spec", "workloadRef", "uid")
	if found && uid != "" && prior["workloadUID"] == uid {
		status["checkpointProgress"] = prior
	}
}
