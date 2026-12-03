package member

import (
	"encoding/json"
	"os"
	"testing"

	apiextensions "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions"
	v1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/schema"
	"k8s.io/apiextensions-apiserver/pkg/apiserver/schema/pruning"
	"sigs.k8s.io/yaml"
)

func TestRuntimeCompletionEvidenceSurvivesAPISchemaPruning(t *testing.T) {
	data, err := os.ReadFile("../../config/crd/trainingruntimes.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var crd v1.CustomResourceDefinition
	if err = yaml.Unmarshal(data, &crd); err != nil {
		t.Fatal(err)
	}
	var internal apiextensions.JSONSchemaProps
	if err = v1.Convert_v1_JSONSchemaProps_To_apiextensions_JSONSchemaProps(crd.Spec.Versions[0].Schema.OpenAPIV3Schema, &internal, nil); err != nil {
		t.Fatal(err)
	}
	structural, err := schema.NewStructural(&internal)
	if err != nil {
		t.Fatal(err)
	}
	for _, aggregated := range []bool{false, true} {
		status := map[string]interface{}{"phase": "Completed", "completedRanks": float64(1), "pods": []interface{}{map[string]interface{}{"name": "worker-0", "uid": "pod-uid", "state": "Completed", "completion": map[string]interface{}{"podUID": "pod-uid", "nodeName": "node", "exitCode": float64(0), "finishedAt": "2026-11-30T00:00:00Z"}}}}
		status["checkpointProgress"] = map[string]interface{}{"checkpointID": "round-1", "commonStep": float64(42), "worldSize": float64(1), "workloadUID": "work", "memberWorkloadUID": "member", "observedAt": "2026-12-03T00:00:00Z", "pods": map[string]interface{}{"worker-0": "pod-uid"}}
		expected, _ := json.Marshal(status)
		wrapped := status
		if aggregated {
			wrapped = map[string]interface{}{"clusters": []interface{}{map[string]interface{}{"clusterName": "aws1", "status": status}}}
		}
		obj := map[string]interface{}{"apiVersion": "training.dcnlab.com/v1alpha1", "kind": "TrainingRuntime", "status": wrapped}
		pruning.Prune(obj, structural, true)
		actual := obj["status"].(map[string]interface{})
		if aggregated {
			actual = actual["clusters"].([]interface{})[0].(map[string]interface{})["status"].(map[string]interface{})
		}
		got, _ := json.Marshal(actual)
		if string(got) != string(expected) {
			t.Fatalf("aggregated=%v completion evidence pruned: %s", aggregated, got)
		}
	}
}
