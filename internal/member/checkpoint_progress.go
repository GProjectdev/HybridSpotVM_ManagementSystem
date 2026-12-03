package member

import "k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

// Keep the first paused common-step observation across resume. This is NOT a
// durable checkpoint receipt: management must separately verify all exports.
func retainCheckpointProgress(old *unstructured.Unstructured, status map[string]interface{}) {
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
