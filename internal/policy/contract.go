package policy

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
)

const (
	Group   = "training.dcnlab.com"
	Version = "v1alpha1"

	DefaultAlpha                  = 0.8
	DefaultForecastHorizonSeconds = int64(3600)
	DefaultCheckpointSeconds      = int64(120)
	// The current hourly prediction contract supplies a recovery-point fallback
	// when Spot contributes no hazard. This is not an optimum from the paper.
	RiskRefreshCheckpointSeconds = int64(3600)
	DefaultControlPort           = int64(8298)
	DefaultAWSCluster            = "aws"

	StatusPolicyPath     = "policy"
	StatusCheckpointPath = "checkpoint"
)

var (
	NodeRequestGVK       = schema.GroupVersionKind{Group: Group, Version: Version, Kind: "NodeRequest"}
	SpotRiskProfileGVK   = schema.GroupVersionKind{Group: Group, Version: Version, Kind: "SpotRiskProfile"}
	TrainingRuntimeGVK   = schema.GroupVersionKind{Group: Group, Version: Version, Kind: "TrainingRuntime"}
	SpotRecoveryGVK      = schema.GroupVersionKind{Group: Group, Version: Version, Kind: "SpotRecovery"}
	StatefulSetGVK       = schema.GroupVersionKind{Group: "apps", Version: "v1", Kind: "StatefulSet"}
	NodeProvisionGVK     = schema.GroupVersionKind{Group: "ml.dcn.ssu.ac.kr", Version: Version, Kind: "NodeProvision"}
	FluidMigrationGVK    = schema.GroupVersionKind{Group: "fluidcr.dcnlab.com", Version: Version, Kind: "FluidCRMigration"}
	PropagationPolicyGVK = schema.GroupVersionKind{
		Group:   "policy.karmada.io",
		Version: "v1alpha1",
		Kind:    "PropagationPolicy",
	}
)

type WorkloadRef struct {
	APIVersion string
	Kind       string
	Name       string
	UID        types.UID
}

type RuntimeSnapshot struct {
	CheckpointProgress   map[string]interface{}
	IterationTimeSeconds float64
	IterationMethod      string
	IterationAggregation string
	IterationRankCount   int64
	IterationStartStep   int64
	IterationEndStep     int64
	IterationSamples     int64
	IterationObservedAt  string
	Name                 string
	Generation           int64
	WorkloadUID          types.UID
	StatusWorkloadUID    types.UID
	MemberWorkloadUID    types.UID
	SourceCluster        string
	Phase                string
	ExpectedWorldSize    int64
	Port                 int64
	Container            string
	GlobalStep           int64
	CheckpointID         string
	ReadyRanks           int64
	WorldSize            int64
	ObservedGeneration   int64
	Pods                 []PodRuntime
	ObservedAt           string
}

type PodRuntime struct {
	SurvivorCheckpointID string
	Name                 string
	UID                  string
	Rank                 int64
	GlobalStep           int64
	PreviousGlobalStep   int64
	CheckpointID         string
	ObservedAt           string
	PreviousObservedAt   string
}

type RiskSnapshot struct {
	IndependentPrices    bool
	PricesReady          bool
	PriceObservedAt      string
	PriceValidUntil      string
	Name                 string
	Generation           int64
	ObservedGeneration   int64
	LambdaPerHour        float64
	ObservedAt           string
	ValidUntil           string
	Ready                bool
	Source               string
	SpotPricePerHour     float64
	OnDemandPricePerHour float64
	Provider             string
	Region               string
	AvailabilityZone     string
	InstanceType         string
}

type CapacityDefaults struct {
	Mode               string
	ExistingNodes      []ExistingCapacityNode
	readError          error
	AWSCluster         string
	Region             string
	AvailabilityZone   string
	InstanceType       string
	AMI                string
	CredentialsName    string
	CredentialsNS      string
	SubnetID           string
	VPCID              string
	SecurityGroupIDs   []string
	IAMInstanceProfile string
	RootVolumeSizeGB   int64
	HardwareType       string
	NodeLabel          string
}

type CheckpointPolicy struct {
	// GroupHazard means lambda already describes the whole recovery group.
	GroupHazard         bool
	Paper               PaperProfile
	MinIntervalSeconds  int64
	MaxIntervalSeconds  int64
	LastIntervalSeconds int64
	CandidateIntervals  []int64
	RiskBands           []RiskBand
	MeasuredCosts       MeasuredCosts
	Resume              bool
}

type MeasuredCosts struct {
	CheckpointSeconds float64
	CopySeconds       float64
	ObservedAt        string
}

type RiskBand struct {
	MaxLambdaPerHour float64
	IntervalSeconds  int64
}

type PolicyInput struct {
	GroupEconomics  GroupEconomics
	Suspended       bool
	Namespace       string
	PolicyName      string
	PolicyUID       types.UID
	Generation      int64
	WorkloadRef     WorkloadRef
	RuntimeRefName  string
	RiskProfileName string
	SourceCluster   string
	TargetWorkers   int64
	MinOnDemand     int64
	FixedOnDemand   *int64
	Alpha           float64
	ForecastSeconds int64
	Capacity        CapacityDefaults
	Checkpoint      CheckpointPolicy
	Economics       EconomicsPolicy
	VMPolicyMethod  string
	GroupRisk       *GroupRiskPolicy
}

type Decision struct {
	DesaiGroup                *DesaiGroupDecision `json:"desaiGroup,omitempty"`
	DecisionStage             string
	IntervalSource            string
	PriceEvaluated            bool
	EconomicsSource           string
	DesiredWorkers            int64
	OnDemandWorkers           int64
	SpotWorkers               int64
	Alpha                     float64
	ForecastHorizonSeconds    int64
	LambdaPerHour             float64
	CheckpointIntervalSeconds int64
	CostEvaluated             bool
	IntervalCostEvaluated     bool
	ProvisioningBlocked       bool
	Reason                    string
	VMPolicySource            string
	VMPolicyStage             string
	OnDemandHoldUntil         string
	GroupRisk                 *GroupRiskDecision `json:"groupRisk,omitempty"`
}

func ReadPolicySpec(obj *unstructured.Unstructured) PolicyInput {
	var fixedOnDemand *int64
	if value, found, err := unstructured.NestedInt64(obj.Object, "spec", "policy", "fixedOnDemand"); err == nil && found {
		fixedOnDemand = &value
	}
	resume, ok, _ := unstructured.NestedBool(obj.Object, "spec", "checkpoint", "resume")
	if !ok {
		resume = true
	}
	input := PolicyInput{
		Suspended:       obj.GetAnnotations()["training.dcnlab.com/suspend"] == "true",
		Namespace:       obj.GetNamespace(),
		PolicyName:      obj.GetName(),
		PolicyUID:       obj.GetUID(),
		Generation:      obj.GetGeneration(),
		WorkloadRef:     readWorkloadRef(obj),
		RuntimeRefName:  nestedStringDefault(obj.Object, obj.GetName()+"-runtime", "spec", "runtimeRef", "name"),
		RiskProfileName: nestedStringDefault(obj.Object, obj.GetName()+"-risk", "spec", "riskProfileRef", "name"),
		SourceCluster:   nestedStringDefault(obj.Object, "", "spec", "sourceCluster"),
		TargetWorkers:   nestedIntDefault(obj.Object, 0, "spec", "targetWorkers"),
		MinOnDemand:     nestedIntDefault(obj.Object, 0, "spec", "policy", "minOnDemand"),
		FixedOnDemand:   fixedOnDemand,
		VMPolicyMethod:  nestedStringDefault(obj.Object, "legacy-survival", "spec", "policy", "method"),
		Alpha:           clampAlpha(nestedFloatDefault(obj.Object, DefaultAlpha, "spec", "policy", "alpha")),
		ForecastSeconds: maxInt64(1, nestedIntDefault(obj.Object, DefaultForecastHorizonSeconds, "spec", "policy", "forecastHorizonSeconds")),
		Economics: EconomicsPolicy{
			Enabled:                 nestedBoolDefault(obj.Object, false, "spec", "policy", "economics", "enabled"),
			LossCostPerEviction:     nestedFloatDefault(obj.Object, -1, "spec", "policy", "economics", "lossCostPerEviction"),
			ObservedAt:              nestedStringDefault(obj.Object, "", "spec", "policy", "economics", "observedAt"),
			MaxAgeSeconds:           nestedIntDefault(obj.Object, 600, "spec", "policy", "economics", "maxAgeSeconds"),
			OnDemandDurationSeconds: nestedIntDefault(obj.Object, 3600, "spec", "policy", "economics", "onDemandDurationSeconds"),
		},
		Capacity: CapacityDefaults{
			AWSCluster:         nestedStringDefault(obj.Object, DefaultAWSCluster, "spec", "capacity", "aws", "karmadaCluster"),
			Region:             nestedStringDefault(obj.Object, "", "spec", "capacity", "aws", "region"),
			AvailabilityZone:   nestedStringDefault(obj.Object, "", "spec", "capacity", "aws", "availabilityZone"),
			InstanceType:       nestedStringDefault(obj.Object, "", "spec", "capacity", "aws", "instanceType"),
			AMI:                nestedStringDefault(obj.Object, "", "spec", "capacity", "aws", "ami"),
			CredentialsName:    nestedStringDefault(obj.Object, "", "spec", "capacity", "aws", "credentialsRef", "name"),
			CredentialsNS:      nestedStringDefault(obj.Object, "", "spec", "capacity", "aws", "credentialsRef", "namespace"),
			SubnetID:           nestedStringDefault(obj.Object, "", "spec", "capacity", "aws", "subnetId"),
			VPCID:              nestedStringDefault(obj.Object, "", "spec", "capacity", "aws", "vpcId"),
			IAMInstanceProfile: nestedStringDefault(obj.Object, "", "spec", "capacity", "aws", "iamInstanceProfile"),
			RootVolumeSizeGB:   nestedIntDefault(obj.Object, 0, "spec", "capacity", "aws", "rootVolumeSizeGB"),
			HardwareType:       nestedStringDefault(obj.Object, "", "spec", "capacity", "aws", "hardwareType"),
			NodeLabel:          nestedStringDefault(obj.Object, "", "spec", "capacity", "aws", "nodeLabel"),
			SecurityGroupIDs:   nestedStringSlice(obj.Object, "spec", "capacity", "aws", "securityGroupIds"),
		},
		Checkpoint: CheckpointPolicy{
			Paper: PaperProfile{
				Enabled:             nestedBoolDefault(obj.Object, false, "spec", "checkpoint", "paperProfile", "enabled"),
				Asynchronous:        nestedBoolDefault(obj.Object, false, "spec", "checkpoint", "paperProfile", "asynchronous"),
				GPUToDRAMSeconds:    nestedFloatDefault(obj.Object, -1, "spec", "checkpoint", "paperProfile", "gpuToDramSeconds"),
				StorageSeconds:      nestedFloatDefault(obj.Object, -1, "spec", "checkpoint", "paperProfile", "storageSeconds"),
				CheckpointGiB:       nestedFloatDefault(obj.Object, 0, "spec", "checkpoint", "paperProfile", "checkpointGiB"),
				BufferGiB:           nestedFloatDefault(obj.Object, 0, "spec", "checkpoint", "paperProfile", "bufferGiB"),
				ObservedAt:          nestedStringDefault(obj.Object, "", "spec", "checkpoint", "paperProfile", "observedAt"),
				CandidateIterations: nestedIntSlice(obj.Object, "spec", "checkpoint", "paperProfile", "candidateIterations"),
			},
			MinIntervalSeconds:  nestedIntDefault(obj.Object, 0, "spec", "checkpoint", "minIntervalSeconds"),
			MaxIntervalSeconds:  nestedIntDefault(obj.Object, 0, "spec", "checkpoint", "maxIntervalSeconds"),
			LastIntervalSeconds: nestedIntDefault(obj.Object, nestedIntDefault(obj.Object, 0, "status", StatusCheckpointPath, "checkpointIntervalSeconds"), "status", StatusCheckpointPath, "lastSelectedIntervalSeconds"),
			CandidateIntervals:  nestedIntSlice(obj.Object, "spec", "checkpoint", "candidateIntervalSeconds"),
			RiskBands:           nestedRiskBands(obj.Object, "spec", "checkpoint", "riskBands"),
			MeasuredCosts:       readMeasuredCosts(obj.Object),
			Resume:              resume,
		},
	}
	readExistingCapacity(obj, &input.Capacity)
	return input
}

// ReadPolicyInput resolves verified execution placement without rewriting user intent.
// Status from a different policy, workload, or initial intent is never adopted.
func ReadPolicyInput(obj *unstructured.Unstructured) PolicyInput {
	input := ReadPolicySpec(obj)
	state, found, err := unstructured.NestedMap(obj.Object, "status", "placement")
	if err != nil || !found || input.PolicyUID == "" || input.WorkloadRef.UID == "" {
		return input
	}
	if state["verified"] != true || state["policyUID"] != string(input.PolicyUID) ||
		state["workloadUID"] != string(input.WorkloadRef.UID) ||
		state["initialSourceCluster"] != input.SourceCluster || state["initialRuntimeName"] != input.RuntimeRefName {
		return input
	}
	cluster, _ := state["activeCluster"].(string)
	name, _, _ := unstructured.NestedString(state, "runtimeRef", "name")
	if cluster != "" && name != "" {
		input.SourceCluster, input.RuntimeRefName = cluster, name
	}
	return input
}

func ReadRuntimeStatus(obj *unstructured.Unstructured, sourceCluster string) RuntimeSnapshot {
	selected := obj.Object
	for _, cluster := range nestedMapSlice(obj.Object, "status", "clusters") {
		if name, _, _ := unstructured.NestedString(cluster, "clusterName"); name == sourceCluster {
			if status, ok, _ := unstructured.NestedMap(cluster, "status"); ok {
				selected = map[string]interface{}{"status": status}
			} else {
				selected = cluster
			}
			break
		}
	}
	observed := nestedIntDefault(selected, 0, "status", "observedGeneration")
	uid := nestedStringDefault(selected, "", "status", "observedTemplateUID")
	templateGeneration := nestedIntDefault(selected, 0, "status", "observedTemplateGeneration")
	if uid != "" || templateGeneration != 0 {
		if uid != string(obj.GetUID()) || observed < 1 || templateGeneration < 1 {
			observed = 0
		} else {
			observed = templateGeneration
		}
	}
	checkpointProgress, _, _ := unstructured.NestedMap(selected, "status", "checkpointProgress")
	return RuntimeSnapshot{
		CheckpointProgress:   checkpointProgress,
		IterationTimeSeconds: nestedFloatDefault(selected, 0, "status", "iterationTimeSeconds"),
		IterationMethod:      nestedStringDefault(selected, "", "status", "iterationMeasurement", "method"),
		IterationAggregation: nestedStringDefault(selected, "", "status", "iterationMeasurement", "aggregation"),
		IterationRankCount:   nestedIntDefault(selected, 0, "status", "iterationMeasurement", "rankCount"),
		IterationStartStep:   nestedIntDefault(selected, 0, "status", "iterationMeasurement", "startStep"),
		IterationEndStep:     nestedIntDefault(selected, 0, "status", "iterationMeasurement", "endStep"),
		IterationSamples:     nestedIntDefault(selected, 0, "status", "iterationMeasurement", "samples"),
		IterationObservedAt:  nestedStringDefault(selected, "", "status", "iterationMeasurement", "observedAt"),
		Name:                 obj.GetName(),
		Generation:           obj.GetGeneration(),
		WorkloadUID:          types.UID(nestedStringDefault(obj.Object, "", "spec", "workloadRef", "uid")),
		StatusWorkloadUID:    types.UID(nestedStringDefault(selected, "", "status", "workloadUID")),
		MemberWorkloadUID:    types.UID(nestedStringDefault(selected, "", "status", "memberWorkloadUID")),
		SourceCluster:        nestedStringDefault(obj.Object, sourceCluster, "spec", "sourceCluster"),
		Phase:                nestedStringDefault(selected, "", "status", "phase"),
		ExpectedWorldSize:    nestedIntDefault(obj.Object, 0, "spec", "expectedWorldSize"),
		Port:                 nestedIntDefault(obj.Object, DefaultControlPort, "spec", "port"),
		Container:            nestedStringDefault(obj.Object, "", "spec", "container"),
		GlobalStep:           nestedIntDefault(selected, 0, "status", "globalStep"),
		CheckpointID:         nestedStringDefault(selected, "", "status", "checkpointID"),
		ReadyRanks:           nestedIntDefault(selected, 0, "status", "readyRanks"),
		WorldSize:            nestedIntDefault(selected, 0, "status", "worldSize"),
		ObservedGeneration:   observed,
		Pods:                 readRuntimePods(selected),
		ObservedAt:           nestedStringDefault(selected, "", "status", "observedAt"),
	}
}

func ReadRiskStatus(obj *unstructured.Unstructured) RiskSnapshot {
	return RiskSnapshot{
		IndependentPrices:    nestedStringDefault(obj.Object, "", "spec", "pricing", "source") == "aws",
		PricesReady:          nestedBoolDefault(obj.Object, false, "status", "prices", "ready"),
		PriceObservedAt:      nestedStringDefault(obj.Object, "", "status", "prices", "observedAt"),
		PriceValidUntil:      nestedStringDefault(obj.Object, "", "status", "prices", "validUntil"),
		Name:                 obj.GetName(),
		Generation:           obj.GetGeneration(),
		ObservedGeneration:   nestedIntDefault(obj.Object, 0, "status", "observedGeneration"),
		LambdaPerHour:        nestedFloatDefault(obj.Object, nestedFloatDefault(obj.Object, -1, "spec", "staticLambdaPerHour"), "status", "lambdaPerHour"),
		ObservedAt:           nestedStringDefault(obj.Object, "", "status", "observedAt"),
		ValidUntil:           nestedStringDefault(obj.Object, "", "status", "validUntil"),
		Ready:                nestedBoolDefault(obj.Object, false, "status", "ready"),
		Source:               nestedStringDefault(obj.Object, "", "status", "source"),
		SpotPricePerHour:     nestedFloatDefault(obj.Object, 0, "status", "prices", "spotPricePerHour"),
		OnDemandPricePerHour: nestedFloatDefault(obj.Object, 0, "status", "prices", "onDemandPricePerHour"),
		Provider:             nestedStringDefault(obj.Object, "", "spec", "provider"),
		Region:               nestedStringDefault(obj.Object, "", "spec", "region"),
		AvailabilityZone:     nestedStringDefault(obj.Object, "", "spec", "availabilityZone"),
		InstanceType:         nestedStringDefault(obj.Object, "", "spec", "instanceType"),
	}
}

func Decide(input PolicyInput, runtime RuntimeSnapshot, risk RiskSnapshot) Decision {
	return DecideAt(input, runtime, risk, time.Now().UTC())
}

func ValidateFixedComposition(input PolicyInput) error {
	if err := validateGroupRisk(input); err != nil {
		return err
	}
	if input.VMPolicyMethod != "" && input.VMPolicyMethod != "legacy-survival" && input.VMPolicyMethod != "paper-eq6-7" && input.VMPolicyMethod != GroupRiskMethod && input.VMPolicyMethod != DesaiGroupMethod {
		return fmt.Errorf("unsupported spec.policy.method")
	}
	if input.VMPolicyMethod == "paper-eq6-7" && (input.MinOnDemand < 0 || input.MinOnDemand > input.TargetWorkers || input.Economics.OnDemandDurationSeconds < 0 || input.Economics.OnDemandDurationSeconds > 86400) {
		return fmt.Errorf("invalid paper policy minimum capacity or OD duration")
	}
	if input.VMPolicyMethod == DesaiGroupMethod {
		if err := validateDesaiGroup(input); err != nil {
			return err
		}
	}
	if input.FixedOnDemand == nil {
		return nil
	}
	count := *input.FixedOnDemand
	if count < 0 || count > input.TargetWorkers || count < input.MinOnDemand {
		return fmt.Errorf("spec.policy.fixedOnDemand must be nonnegative, >= minOnDemand, and <= targetWorkers")
	}
	return nil
}

func DecideAt(input PolicyInput, runtime RuntimeSnapshot, risk RiskSnapshot, now time.Time) Decision {
	desired := input.TargetWorkers
	alpha := clampAlpha(input.Alpha)
	horizonSeconds := maxInt64(1, input.ForecastSeconds)
	if ValidateFixedComposition(input) != nil {
		return Decision{DesiredWorkers: desired, Alpha: alpha, ForecastHorizonSeconds: horizonSeconds, ProvisioningBlocked: true, Reason: "invalid_spec"}
	}
	if !PricesFresh(risk, now) {
		return Decision{ProvisioningBlocked: true, Reason: "prices_unavailable_or_expired"}
	}
	riskKnown := risk.Ready && finite(risk.LambdaPerHour) && risk.LambdaPerHour >= 0
	if !riskKnown {
		return Decision{DesiredWorkers: desired, Alpha: alpha, ForecastHorizonSeconds: horizonSeconds, LambdaPerHour: risk.LambdaPerHour, CheckpointIntervalSeconds: applyIntervalBounds(conservativeInterval(input.Checkpoint), input.Checkpoint), CostEvaluated: false, ProvisioningBlocked: true, Reason: "risk_unavailable"}
	}
	if input.VMPolicyMethod == GroupRiskMethod {
		return decideGroupRisk(input, runtime, risk, now)
	}
	if input.VMPolicyMethod == DesaiGroupMethod {
		return decideDesaiGroup(input, runtime, risk, now)
	}
	spot := maxStableSpotWorkers(desired, risk.LambdaPerHour, float64(horizonSeconds)/3600, alpha)
	if input.VMPolicyMethod == "paper-eq6-7" {
		// Eq.6/7 is per DP shard; the shared baseline throughput cancels.
		// Do not multiply the hazard by the number of Spot shards as the
		// legacy joint-survival allocation does.
		spot = maxInt64(0, desired-input.MinOnDemand)
		if math.Exp(-risk.LambdaPerHour*float64(horizonSeconds)/3600) < alpha {
			spot = 0
		}
	}
	onDemand := desired - spot
	if onDemand < input.MinOnDemand {
		onDemand = input.MinOnDemand
		spot = desired - onDemand
	}
	fallback, costEvaluated := economicFallback(input, risk, now)
	reason := "independent_spot_survival"
	priceEvaluated := finite(risk.SpotPricePerHour) && risk.SpotPricePerHour > 0 &&
		finite(risk.OnDemandPricePerHour) && risk.OnDemandPricePerHour > 0
	if priceEvaluated && risk.SpotPricePerHour >= risk.OnDemandPricePerHour {
		spot, onDemand = 0, desired
		reason = "spot_price_not_cheaper"
	}
	if fallback {
		spot, onDemand = 0, desired
		reason = "expected_eviction_loss_exceeds_od_cost"
	}
	// Explicit composition affects allocation only; measured risk still drives checkpoints.
	if input.FixedOnDemand != nil {
		onDemand = *input.FixedOnDemand
		spot = desired - onDemand
		reason = "fixed_worker_composition"
	}
	vmSource, vmStage := "legacy-independent-survival", "Bootstrap"
	if input.VMPolicyMethod == "paper-eq6-7" {
		vmSource, vmStage = "desai-section-4.3-equations-6-7-fixed-world", "ThroughputOnlyBootstrap"
		if costEvaluated {
			vmStage = "MeasuredLossAndThroughput"
		}
		if reason == "independent_spot_survival" {
			reason = "paper_effective_spot_throughput"
		}
	}
	if input.FixedOnDemand != nil {
		vmStage = "StaticCompositionControl"
	}
	interval, intervalEvaluated, source := CheckpointIntervalDecision(input.Checkpoint, risk, runtime, spot, now)
	stage := "Bootstrap"
	if intervalEvaluated {
		stage = "CheckpointMeasured"
		if input.Checkpoint.Paper.Enabled {
			stage = "PaperMeasured"
		}
	}
	if costEvaluated {
		stage = "EconomicsEvaluated"
	}
	economicsSource := ""
	if costEvaluated {
		economicsSource = input.Economics.Source
		if economicsSource == "" {
			economicsSource = "operator-calibration"
		}
	}
	return Decision{VMPolicySource: vmSource, VMPolicyStage: vmStage, DecisionStage: stage, IntervalSource: source, PriceEvaluated: priceEvaluated, EconomicsSource: economicsSource, DesiredWorkers: desired, OnDemandWorkers: maxInt64(0, onDemand), SpotWorkers: maxInt64(0, spot), Alpha: alpha, ForecastHorizonSeconds: horizonSeconds, LambdaPerHour: risk.LambdaPerHour, CheckpointIntervalSeconds: interval, CostEvaluated: costEvaluated, IntervalCostEvaluated: intervalEvaluated, Reason: reason}
}

// MeasuredCostMaxAge allows one configured checkpoint interval plus completion
// and reconciliation grace. Invalid scheduler bounds retain the legacy budget.
func MeasuredCostMaxAge(maxIntervalSeconds int64) time.Duration {
	const grace = 10 * time.Minute
	if maxIntervalSeconds <= 0 || maxIntervalSeconds > math.MaxInt32 {
		return grace
	}
	return time.Duration(maxIntervalSeconds)*time.Second + grace
}

// Freshness follows the effective, hourly-bounded interval plus grace.
// The original measurement timestamp remains unchanged and future/expired
// samples are still rejected. Before any interval is selected, retain the
// bootstrap freshness budget.
func CheckpointCostMaxAge(checkpoint CheckpointPolicy) time.Duration {
	interval := checkpoint.MaxIntervalSeconds
	if interval == 0 {
		interval = checkpoint.LastIntervalSeconds
	}
	if interval > MaximumCheckpointIntervalSeconds && interval <= math.MaxInt32 {
		interval = MaximumCheckpointIntervalSeconds
	}
	return MeasuredCostMaxAge(interval)
}

func noSpotHazard(risk RiskSnapshot, spotWorkers int64) bool {
	return risk.Ready && finite(risk.LambdaPerHour) && risk.LambdaPerHour >= 0 && spotWorkers >= 0 && (risk.LambdaPerHour == 0 || spotWorkers == 0)
}

// CheckpointIntervalDecision keeps the operational hourly fallback distinct
// from a cost optimum in policy and coordinator telemetry.
func CheckpointIntervalDecision(checkpoint CheckpointPolicy, risk RiskSnapshot, runtime RuntimeSnapshot, spotWorkers int64, now time.Time) (int64, bool, string) {
	interval, evaluated := AdaptiveCheckpointInterval(checkpoint, risk, runtime, spotWorkers, now)
	source := "risk-band-bootstrap"
	if checkpoint.GroupHazard {
		source = "user-interval-awaiting-checkpoint-measurement"
	}
	if noSpotHazard(risk, spotWorkers) {
		source = "hourly-risk-refresh-fallback"
	} else if evaluated {
		source = "checkpoint-cost-analytic"
		if checkpoint.GroupHazard {
			source = "synchronous-group-checkpoint-cost-analytic"
		}
		if checkpoint.Paper.Enabled {
			source = "paper-equations-1-5-analytic"
		}
	}
	return applyIntervalBounds(interval, checkpoint), evaluated, source
}

func AdaptiveCheckpointInterval(checkpoint CheckpointPolicy, risk RiskSnapshot, runtime RuntimeSnapshot, spotWorkers int64, now time.Time) (int64, bool) {
	if noSpotHazard(risk, spotWorkers) {
		return applyIntervalBounds(RiskRefreshCheckpointSeconds, checkpoint), false
	}
	if checkpoint.Paper.Enabled {
		selection, err := SelectPaperInterval(checkpoint, runtime, risk, now)
		if err != nil {
			return applyIntervalBounds(EstimateCheckpointIntervalSeconds(checkpoint, risk, runtime), checkpoint), false
		}
		return selection.Seconds, true
	}
	measured := checkpoint.MeasuredCosts
	observedAt, err := time.Parse(time.RFC3339, measured.ObservedAt)
	if err != nil || observedAt.After(now) || now.Sub(observedAt) > CheckpointCostMaxAge(checkpoint) || measured.CheckpointSeconds <= 0 || measured.CopySeconds < 0 || !finite(measured.CheckpointSeconds) || !finite(measured.CopySeconds) || !risk.Ready || risk.LambdaPerHour < 0 || !finite(risk.LambdaPerHour) || spotWorkers < 0 {
		return EstimateCheckpointIntervalSeconds(checkpoint, risk, runtime), false
	}
	lambdaJobPerSecond := risk.LambdaPerHour * float64(spotWorkers) / 3600
	if checkpoint.GroupHazard {
		lambdaJobPerSecond = risk.LambdaPerHour / 3600
	}
	lower, upper, err := checkpointIntervalBounds(checkpoint)
	if err != nil {
		return EstimateCheckpointIntervalSeconds(checkpoint, risk, runtime), false
	}
	// This seconds-domain objective is the existing CRIU cost adaptation, not
	// evidence of the paper's asynchronous GPU-to-DRAM buffering assumptions.
	best, err := optimalIntegerInterval(measured.CheckpointSeconds, measured.CopySeconds, 1, lambdaJobPerSecond/2, lower, upper)
	if err != nil {
		return EstimateCheckpointIntervalSeconds(checkpoint, risk, runtime), false
	}
	return best, true
}

func finite(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}

func RiskFreshForPolicy(input PolicyInput, risk RiskSnapshot, now time.Time) bool {
	if !risk.Ready || risk.ObservedGeneration != risk.Generation || risk.ObservedGeneration == 0 {
		return false
	}
	if risk.ValidUntil == "" {
		return false
	}
	validUntil, err := time.Parse(time.RFC3339, risk.ValidUntil)
	return err == nil && !now.After(validUntil)
}

func RuntimeReadyForCheckpoint(input PolicyInput, runtime RuntimeSnapshot, now time.Time) bool {
	if runtime.WorkloadUID != input.WorkloadRef.UID || runtime.WorkloadUID == "" {
		return false
	}
	if runtime.StatusWorkloadUID != input.WorkloadRef.UID || runtime.MemberWorkloadUID == "" {
		return false
	}
	if runtime.Phase != "Running" {
		return false
	}
	if runtime.ObservedGeneration != runtime.Generation || runtime.ObservedGeneration == 0 {
		return false
	}
	worldSize := firstPositive(runtime.WorldSize, runtime.ExpectedWorldSize, input.TargetWorkers)
	if worldSize == 0 || runtime.ReadyRanks != worldSize || int64(len(runtime.Pods)) != worldSize || worldSize != input.TargetWorkers {
		return false
	}
	observedAt, err := time.Parse(time.RFC3339, runtime.ObservedAt)
	if err != nil {
		return false
	}
	if observedAt.After(now) || now.Sub(observedAt) > 2*time.Minute {
		return false
	}
	ranks := map[int64]bool{}
	checkpointID := ""
	checkpointInitialized := false
	for _, pod := range runtime.Pods {
		if pod.Name == "" || pod.UID == "" || pod.Rank < 0 || pod.Rank >= worldSize || ranks[pod.Rank] {
			return false
		}
		ranks[pod.Rank] = true
		effectiveCheckpoint := pod.CheckpointID
		if pod.SurvivorCheckpointID != "" {
			effectiveCheckpoint = pod.SurvivorCheckpointID
		}
		if !checkpointInitialized {
			checkpointID = effectiveCheckpoint
			checkpointInitialized = true
		} else if effectiveCheckpoint != checkpointID {
			return false
		}
		podObservedAt, err := time.Parse(time.RFC3339, pod.ObservedAt)
		if err != nil || podObservedAt.After(now) || now.Sub(podObservedAt) > 2*time.Minute {
			return false
		}
	}
	return true
}

func EstimateCheckpointIntervalSeconds(checkpoint CheckpointPolicy, risk RiskSnapshot, runtime RuntimeSnapshot) int64 {
	if checkpoint.GroupHazard {
		return applyIntervalBounds(checkpoint.MaxIntervalSeconds, checkpoint)
	}
	if runtime.WorldSize > 0 && runtime.ReadyRanks < runtime.WorldSize {
		return applyIntervalBounds(60, checkpoint)
	}
	if !risk.Ready || risk.LambdaPerHour < 0 {
		return conservativeInterval(checkpoint)
	}
	for _, band := range riskBandsOrDefault(checkpoint) {
		if risk.LambdaPerHour <= band.MaxLambdaPerHour {
			return applyIntervalBounds(band.IntervalSeconds, checkpoint)
		}
	}
	return applyIntervalBounds(30, checkpoint)
}

func NextCheckpointDue(now time.Time, lastStartedAt string, intervalSeconds int64) bool {
	if intervalSeconds <= 0 {
		intervalSeconds = DefaultCheckpointSeconds
	}
	if lastStartedAt == "" {
		return true
	}
	parsed, err := time.Parse(time.RFC3339, lastStartedAt)
	if err != nil {
		return true
	}
	return !now.Before(parsed.Add(time.Duration(intervalSeconds) * time.Second))
}

func maxStableSpotWorkers(total int64, lambdaPerHour float64, horizonHours float64, alpha float64) int64 {
	if total <= 0 {
		return 0
	}
	if lambdaPerHour == 0 || horizonHours <= 0 {
		return total
	}
	if lambdaPerHour < 0 {
		return 0
	}
	maxSpot := int64(math.Floor(-math.Log(alpha) / (lambdaPerHour * horizonHours)))
	if maxSpot > total {
		maxSpot = total
	}
	return maxInt64(0, maxSpot)
}

func readWorkloadRef(obj *unstructured.Unstructured) WorkloadRef {
	uid, _, _ := unstructured.NestedString(obj.Object, "spec", "workloadRef", "uid")
	return WorkloadRef{APIVersion: nestedStringDefault(obj.Object, "", "spec", "workloadRef", "apiVersion"), Kind: nestedStringDefault(obj.Object, "", "spec", "workloadRef", "kind"), Name: nestedStringDefault(obj.Object, "", "spec", "workloadRef", "name"), UID: types.UID(uid)}
}

func readRuntimePods(obj map[string]interface{}) []PodRuntime {
	items := nestedMapSlice(obj, "status", "pods")
	pods := make([]PodRuntime, 0, len(items))
	for _, item := range items {
		pods = append(pods, PodRuntime{SurvivorCheckpointID: nestedStringDefault(item, "", "survivorResume", "checkpointID"), Name: nestedStringDefault(item, "", "name"), UID: nestedStringDefault(item, "", "uid"), Rank: nestedIntDefault(item, 0, "rank"), GlobalStep: nestedIntDefault(item, 0, "globalStep"), PreviousGlobalStep: nestedIntDefault(item, 0, "previousGlobalStep"), CheckpointID: nestedStringDefault(item, "", "checkpointID"), ObservedAt: nestedStringDefault(item, "", "observedAt"), PreviousObservedAt: nestedStringDefault(item, "", "previousObservedAt")})
	}
	return pods
}

func nestedStringDefault(obj map[string]interface{}, def string, fields ...string) string {
	value, ok, _ := unstructured.NestedString(obj, fields...)
	if !ok || value == "" {
		return def
	}
	return value
}

func nestedBoolDefault(obj map[string]interface{}, def bool, fields ...string) bool {
	value, ok, _ := unstructured.NestedBool(obj, fields...)
	if !ok {
		return def
	}
	return value
}

func nestedIntDefault(obj map[string]interface{}, def int64, fields ...string) int64 {
	if value, ok, _ := unstructured.NestedInt64(obj, fields...); ok {
		return value
	}
	if value, ok, _ := unstructured.NestedFloat64(obj, fields...); ok {
		return int64(value)
	}
	if value, ok, _ := unstructured.NestedString(obj, fields...); ok {
		if parsed, err := strconv.ParseInt(value, 10, 64); err == nil {
			return parsed
		}
	}
	return def
}

func nestedFloatDefault(obj map[string]interface{}, def float64, fields ...string) float64 {
	if value, ok, _ := unstructured.NestedFloat64(obj, fields...); ok {
		return value
	}
	if value, ok, _ := unstructured.NestedInt64(obj, fields...); ok {
		return float64(value)
	}
	if value, ok, _ := unstructured.NestedString(obj, fields...); ok {
		if parsed, err := strconv.ParseFloat(value, 64); err == nil {
			return parsed
		}
	}
	return def
}

func nestedStringSlice(obj map[string]interface{}, fields ...string) []string {
	raw, ok, _ := unstructured.NestedStringSlice(obj, fields...)
	if ok {
		return raw
	}
	return nil
}

func nestedIntSlice(obj map[string]interface{}, fields ...string) []int64 {
	raw, ok, _ := unstructured.NestedSlice(obj, fields...)
	if !ok {
		return nil
	}
	out := make([]int64, 0, len(raw))
	for _, item := range raw {
		switch typed := item.(type) {
		case int64:
			out = append(out, typed)
		case int:
			out = append(out, int64(typed))
		case float64:
			out = append(out, int64(typed))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func nestedMapSlice(obj map[string]interface{}, fields ...string) []map[string]interface{} {
	raw, ok, _ := unstructured.NestedSlice(obj, fields...)
	if !ok {
		return nil
	}
	out := make([]map[string]interface{}, 0, len(raw))
	for _, item := range raw {
		if typed, ok := item.(map[string]interface{}); ok {
			out = append(out, typed)
		}
	}
	return out
}

func nestedRiskBands(obj map[string]interface{}, fields ...string) []RiskBand {
	raw := nestedMapSlice(obj, fields...)
	bands := make([]RiskBand, 0, len(raw))
	for _, item := range raw {
		bands = append(bands, RiskBand{MaxLambdaPerHour: nestedFloatDefault(item, 0, "maxLambdaPerHour"), IntervalSeconds: nestedIntDefault(item, 0, "intervalSeconds")})
	}
	sort.Slice(bands, func(i, j int) bool { return bands[i].MaxLambdaPerHour < bands[j].MaxLambdaPerHour })
	return bands
}

func readMeasuredCosts(obj map[string]interface{}) MeasuredCosts {
	costs := MeasuredCosts{
		CheckpointSeconds: nestedFloatDefault(obj, 0, "spec", "checkpoint", "measuredCosts", "checkpointSeconds"),
		CopySeconds:       nestedFloatDefault(obj, 0, "spec", "checkpoint", "measuredCosts", "copySeconds"),
		ObservedAt:        nestedStringDefault(obj, "", "spec", "checkpoint", "measuredCosts", "observedAt"),
	}
	if _, ok, _ := unstructured.NestedMap(obj, "status", StatusCheckpointPath, "measuredCosts"); !ok {
		return costs
	}
	return MeasuredCosts{
		CheckpointSeconds: nestedFloatDefault(obj, 0, "status", StatusCheckpointPath, "measuredCosts", "checkpointSeconds"),
		CopySeconds:       nestedFloatDefault(obj, 0, "status", StatusCheckpointPath, "measuredCosts", "copySeconds"),
		ObservedAt:        nestedStringDefault(obj, "", "status", StatusCheckpointPath, "measuredCosts", "observedAt"),
	}
}
func riskBandsOrDefault(checkpoint CheckpointPolicy) []RiskBand {
	if len(checkpoint.RiskBands) > 0 {
		return checkpoint.RiskBands
	}
	return []RiskBand{{MaxLambdaPerHour: 0.02, IntervalSeconds: 600}, {MaxLambdaPerHour: 0.05, IntervalSeconds: 300}, {MaxLambdaPerHour: 0.10, IntervalSeconds: 120}, {MaxLambdaPerHour: 0.20, IntervalSeconds: 60}}
}

func conservativeInterval(checkpoint CheckpointPolicy) int64 {
	return applyIntervalBounds(60, checkpoint)
}

func applyIntervalBounds(interval int64, checkpoint CheckpointPolicy) int64 {
	lower, upper, err := checkpointIntervalBounds(checkpoint)
	if err != nil {
		return DefaultCheckpointSeconds // Controllers reject invalid bounds before scheduling.
	}
	return min(upper, max(lower, interval))
}

func firstPositive(values ...int64) int64 {
	for _, value := range values {
		if value > 0 {
			return value
		}
	}
	return 0
}

func clampAlpha(value float64) float64 {
	if value <= 0 || value >= 1 {
		return DefaultAlpha
	}
	return value
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

// Risk validity is separate: periodic checkpointing must not depend on prices.
func PricesFresh(risk RiskSnapshot, now time.Time) bool {
	if !risk.IndependentPrices {
		return true
	} // legacy feed validity uses risk validity
	at, e := time.Parse(time.RFC3339Nano, risk.PriceObservedAt)
	until, f := time.Parse(time.RFC3339Nano, risk.PriceValidUntil)
	return risk.PricesReady && e == nil && f == nil && !at.After(now) && now.Before(until)
}
