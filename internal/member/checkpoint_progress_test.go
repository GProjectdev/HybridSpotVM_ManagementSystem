package member

import (
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"testing"
)

func TestCheckpointProgressSurvivesTemporaryFailureButNotRecreatedWorld(t *testing.T) {
	proof := map[string]interface{}{"workloadUID": "origin", "memberWorkloadUID": "member", "checkpointID": "round-1", "commonStep": int64(20), "observedAt": "2026-12-03T00:00:00Z", "pods": map[string]interface{}{"a-0": "pod-uid"}}
	old := &unstructured.Unstructured{Object: map[string]interface{}{"spec": map[string]interface{}{"workloadRef": map[string]interface{}{"uid": "origin"}}, "status": map[string]interface{}{"checkpointProgress": proof}}}
	unavailable := map[string]interface{}{"phase": "Unavailable", "readyRanks": int64(0)}
	retainUnavailableCheckpointProgress(old, unavailable)
	if unavailable["checkpointProgress"] == nil || unavailable["phase"] != "Unavailable" || unavailable["readyRanks"] != int64(0) {
		t.Fatal(unavailable)
	}
	old.Object["status"] = unavailable
	for _, tc := range []struct {
		name, uid, member, checkpoint string
		valid                         bool
	}{{"resume", "pod-uid", "member", "round-1", true}, {"pod-recreated", "other", "member", "round-1", false}, {"work-recreated", "pod-uid", "other", "round-1", false}, {"new-checkpoint", "pod-uid", "member", "round-2", false}} {
		t.Run(tc.name, func(t *testing.T) {
			status := map[string]interface{}{"workloadUID": "origin", "memberWorkloadUID": tc.member, "checkpointID": tc.checkpoint, "pods": []interface{}{map[string]interface{}{"name": "a-0", "uid": tc.uid}}}
			retainCheckpointProgress(old, status)
			if (status["checkpointProgress"] != nil) != tc.valid {
				t.Fatal(status)
			}
		})
	}
}
