[English](components-and-crds.md) | [한국어](components-and-crds.ko.md) · [Documentation index](../README.md)

<a id="overview"></a>

# Components, CRDs and control flow

This reference explains the implemented TrainingRun workflow: what runs, which API objects exist, who creates or updates them, and how to follow one training job through the system. It complements the [usage guide](../usage/system-guide.md).

Reviewed framework source: `5489397fbfb642fe5f4cf82a7902adc2f8698e36` on `feat/onprem-first-training-controllers-20261126` (2026-12-16). Other repository revisions are in [versions.json](../usage/versions.json). `main` publishes these documents, but its implementation is not automatically the reviewed feature-branch implementation. This document describes code behavior, not the current state of a live cluster.

Read in order: [terms](#terms) → [components](#components) → [resource inventory](#inventory) → [TrainingRun](#trainingrun) → [Capacity](#capacity) → [Transition](#transition) → [risk](#risk) → [runtime](#runtime) → [checkpoint/restore](#backend) → [walkthroughs](#walkthroughs) → [inspection](#inspection).

<a id="terms"></a>

## 1. Four terms to distinguish

| Term | Meaning |
|---|---|
| Component / controller | A running process that observes API objects and reconciles the fields/effects it owns. A helper or library is not necessarily a controller. |
| CRD | An API type definition installed in an API server; for example, the schema for TrainingRun. Installing a CRD does not start its controller. |
| CR | One object of that type, such as TrainingRun/training-b. The user or a controller creates it. |
| spec / status | spec is requested intent; status is observed state/evidence. An accepted spec is not a completed operation. |

`metadata.uid` identifies one incarnation of an object; a reused name is not the same object. `metadata.generation` versions its desired state; `status.observedGeneration` says which version was examined. `metadata.resourceVersion` supports optimistic concurrency. Karmada templates and member copies have different UIDs, so origin-template identity and member identity must be checked separately.

<a id="components"></a>

## 2. Components and their actual responsibilities

Management controllers are hosted on management Kubernetes but use Karmada credentials to control Karmada objects. Member controllers use the member API. The location of a controller Pod is not the identity of the API it controls.

| Component / binary | Location / API | Reads | Writes or acts on |
|---|---|---|---|
| TrainingRun Controller<br>`training-run-controller` | Management → Karmada | TrainingRun, StatefulSet, capacity/transition/runtime evidence, risk and prices | Run status except `status.checkpoint`; child CR specs, placement, execution permits |
| TrainingCapacity Controller<br>`training-capacity-controller` | Management → Karmada + member reads | TrainingCapacity, authorized Run/template, member NodeProvision and Node | Capacity status; owned NodeProvision creation/fence/deletion and propagation |
| TrainingTransition Controller<br>`training-transition-controller` | Management → Karmada + member reads | TrainingTransition, Run, capacity readiness, checkpoint and restore evidence | Transition status, target-check Jobs, transition checkpoint and RestoreRequest |
| Checkpoint Coordinator<br>`training-run-checkpoint-coordinator` | Management → Karmada + member reads | TrainingRun, current runtime, risk, actual Spot allocations, measured checkpoint costs | `TrainingRun.status.checkpoint`; owned FluidCRMigration schedule/archive receipts |
| Spot Risk Collector<br>`public-cloud-vm-collector` | Management → Karmada + external APIs | SpotRiskProfile configuration, availability/estimator service, AWS prices | SpotRiskProfile status; idempotent external collection requests |
| TrainingRuntime Controller<br>`training-runtime-controller` | Each training member | TrainingRuntime, actual StatefulSet/Pods, HTTP `/runtime` responses | Member TrainingRuntime status, reflected/aggregated to Karmada |
| Spot Watcher<br>`spot-watcher` | Spot node | AWS IMDSv2 notices and exact local NodeProvision identity | Member `NodeProvision.status.spot` |
| Execution gate helper<br>`training-execution-gate` | Training Pod init container | Exact Pod UID and Run execution permit | Allows the trainer to start when authorized; it is not a VM controller |

The external resource provisioning, checkpoint/restore and volume systems have their own management/member controllers. FluidCR additionally supplies an in-Pod launcher/control endpoint and group-control tools. Karmada scheduler/controllers and Kubernetes StatefulSet/Job controllers remain responsible for their native resources. Availability collection is a separate script/service under `tools/availability/`, not a new CRD in this framework.

The following diagram shows logical contracts. Resources sent to members travel through the configured Karmada propagation path; a management controller is not directly creating every member Pod.

```mermaid
flowchart TB
    User[User] -->|StatefulSet + TrainingRun| Run[TrainingRun Controller]
    Collector[Spot Risk Collector] -->|SpotRiskProfile.status| Run
    Run -->|TrainingCapacity.spec| Capacity[TrainingCapacity Controller]
    Capacity -->|NodeProvision| Provider[Resource provisioning system]
    Provider --> Nodes[GPU nodes]
    Run -->|TrainingTransition| Transition[TrainingTransition Controller]
    Transition -->|Checkpoint / RestoreRequest| Backend[Checkpoint and restore system]
    Coordinator[Checkpoint Coordinator] -->|FluidCRMigration schedule| Backend
    Run -->|PropagationPolicy / OverridePolicy| Karmada[Karmada]
    Karmada --> Workload[Member training StatefulSet / Pods]
    Workload -->|FluidCR runtime responses| Runtime[TrainingRuntime Controller]
    Runtime -->|TrainingRuntime.status| Run
    Runtime -->|TrainingRuntime.status| Coordinator
    Backend -->|Restore evidence| Transition
    Transition -->|TrainingTransition.status| Run
```

<a id="ownership"></a>

### 2.1 The important Run / Capacity / Transition boundary

“Transition manages replacement” is a high-level description, not ownership of every API write. In the current implementation, Run creates immutable transition intent **before** adding target allocations. Run then executes that intent by updating Capacity, placement and execution permits. Transition checks target readiness, requests checkpoint/restore and records progress. Capacity implements requested VM lifecycle effects.

| Action | Actual writer / executor |
|---|---|
| Create TrainingTransition | TrainingRun Controller |
| Append target allocations / request source retirement | TrainingRun Controller updates TrainingCapacity.spec.allocations |
| Create VM / report qualified node | Provisioning system after Capacity creates and dispatches NodeProvision |
| Request transition checkpoint and RestoreRequest | TrainingTransition Controller |
| Change workload placement / issue target execution permit | TrainingRun Controller, after checking backend Prepared and source-fence evidence |
| Verify restored training | Restore system, then Run independently checks current all-rank progress |
| Retire old VM allocations | Run requests Retire; Capacity and provisioning system execute it |
| Complete TrainingTransition | Transition Controller checks verified restore, Run receipt and required cleanup |

Transition is not an admission interceptor that blocks an arbitrary Capacity edit. Safety is implemented by ownership/immutable contracts, Run sequencing, and evidence checks. The code distributes transition control between Run and Transition; it does not place the entire transition state machine in Transition alone.

Internal modules are ordinary functions within these reconcile loops: Run uses `ObserveWorkload`, `transitionTrigger`, `reconcileTransitionIntent` and completion/placement helpers; Capacity uses allocation/template/fence checks; Transition uses `prepareTargets`, `ensureTransitionCheckpoint` and archive/restore checks. These names do not represent additional deployed controllers.

Run owns its general status; Coordinator separately owns `TrainingRun.status.checkpoint`. The Run status writer preserves that sibling field during optimistic updates. This is a deliberate shared-resource / separate-field contract, not two controllers independently replacing the entire status.

<a id="inventory"></a>

## 3. Resource inventory: who creates what?

All project resources below are namespaced. The five primary framework kinds use `training.dcnlab.com/v1alpha1`. Creation of a member copy through propagation is distinct from creation of its Karmada template.

| Kind | Usual creator in this workflow | Where it is used | Purpose |
|---|---|---|---|
| TrainingRun | User | Karmada | Training intent and lifecycle |
| SpotRiskProfile | User / operator | Karmada | Risk/pricing input configuration and observed evidence |
| TrainingCapacity | Run Controller | Karmada | Owned cloud allocation intent |
| TrainingTransition | Run Controller | Karmada | One immutable replacement/recovery operation |
| TrainingRuntime | Run Controller | Karmada → selected member | Observed all-rank state |
| NodeProvision | Capacity Controller | Karmada → cloud member | One VM lifecycle |
| NodeProvisionNetConfig | Operator | Provisioning member | Network/join/software configuration |
| FluidCRMigration | Coordinator, Transition or member checkpoint engine | Karmada / member, according to role | Schedule, one checkpoint round, or retained archive evidence |
| RestoreRequest | Transition Controller | Karmada | Request a verified group restore |
| RestorePlan | Restore management controller | Karmada → source/target members | Member restore execution plan |
| PVMetadata | Volume system management controller for its selected workloads | Karmada → source member | Collect source PV/PVC identity |
| PVMigration | A volume/placement orchestration path or operator | Karmada; volume-system execution | Coordinate target PV/PVC binding when that path is used |

Related API groups: NodeProvision and NodeProvisionNetConfig use `ml.dcn.ssu.ac.kr/v1alpha1`; FluidCRMigration uses `fluidcr.dcnlab.com/v1alpha1`; RestoreRequest, RestorePlan, PVMetadata and PVMigration use `migration.dcnlab.com/v1alpha1`. Different repositories share the migration API group but install different kinds.

The user also supplies ordinary Kubernetes StatefulSet, Service, ConfigMap and PVC objects. Karmada supplies Cluster, PropagationPolicy, OverridePolicy, ResourceBinding, Work and resource interpretation APIs. These are not new CRDs invented by this framework. The user normally does not edit controller-owned child specs or any status field.

| Existing resource | How the framework uses it |
|---|---|
| StatefulSet / Service / PVC | StatefulSet defines replicas, image, trainer command and GPU requests/limits. Service supplies DDP discovery; PVC supplies datasets/checkpoints. |
| PropagationPolicy | Selects resource templates and ordered placement.clusterAffinities; a single-cluster spread constraint keeps one DDP group in one member. |
| OverridePolicy | Applies cloud-specific workload/node placement overrides without duplicating user workload templates. |
| ResourceBinding / Work | Karmada records selected clusters and dispatched resources. These are observed, not replaced by a second custom scheduler. |
| ResourceInterpreterCustomization | Defines health/status reflection and aggregation for custom resources, including member runtime/restore evidence. |

The Karmada owner chain is also useful: Run owns Capacity, Runtime, Transition and its periodic/archive objects; Capacity owns its NodeProvision templates; Transition owns its checkpoint/RestoreRequest and target-check Jobs; the restore management controller makes a request-owned RestorePlan. A propagated member object additionally needs origin-template and member-UID checks, not just a matching name.

<a id="trainingrun"></a>

## 4. TrainingRun — the user training request

Run reads the request and coordinates policy, placement and lifecycle. The referenced StatefulSet must exist in the same namespace; its replicas must equal worldSize. GPU shape, image and trainer command remain in the StatefulSet, not in a duplicate training template inside TrainingRun.

| spec field | Meaning and current behavior |
|---|---|
| workloadRef.name / uid | StatefulSet identity; name required, optional UID pins a particular object. |
| onPremiseCluster / worldSize | Registered on-premise cluster and fixed DDP rank count. |
| mode | Observe (API default) or Execute. Observe does not write placement/capacity/checkpoint actions. Immutable after creation. |
| waitSeconds / preparationSeconds | Allowed on-premise waiting time and cloud preparation lead; defaults 600/600 seconds. Preparation begins relative to confirmed shortage. |
| checkpointSeconds / checkpointMode | Requested periodic interval; Adaptive or Fixed. Effective scheduling remains subject to the 3600-second safety ceiling and evidence gates. |
| runtimePort / container | Runtime endpoint port (default 8298) and trainer container identity. |
| executionGate | UID-bound init-container execution gating; required for cloud Execute. Immutable. |
| suspend | Stops new control/checkpoint work; existing workloads/capacity remain. Deadline/cleanup obligations still matter. |
| completionPolicy | Retain by default. AllRanksSucceeded enables evidence-based completion cleanup and requires gate/container configuration. Immutable. |
| resourcePolicy.method | Default desai-group-v2; other named methods are explicit compatibility choices. |
| resourcePolicy.alpha / forecastSeconds | Throughput-proxy threshold (default 0.8) and decision horizon (default 3600 seconds). |
| resourcePolicy.onDemandSeconds / recoveryMaxAgeSeconds | OD residence duration and accepted recovery evidence age; both default to 3600 seconds. |
| resourcePolicy.minOnDemand / fixedOnDemand | Default method turns any mandatory OD floor into an all-OD group. fixedOnDemand is an explicit static override, not learned optimization. |
| cloud.allowed / cluster | Cloud permission and a distinct registered target member. |
| cloud.templateRef / riskProfileRef | Immutable provisioning-template ConfigMap and matching SpotRiskProfile. Template data key: nodeProvisionSpec.json. |
| cloud.maxWorkers / deadline | Maximum owned workers including overlap/unconfirmed retirement, and absolute RFC3339 stop deadline. |
| cloud.runtimeClassName | Omitted: retain workload runtime selection. Empty string: use member default. |
| failover.enabled / failureGraceSeconds / restartThreshold | Separate failover opt-in; defaults false / 60 seconds / 3 restarts. Cloud overflow permission alone is not this opt-in. |

Immutable Run inputs include workloadRef, onPremiseCluster, worldSize, mode, executionGate and completionPolicy. To move from Observe to Execute, submit a new reviewed Run with the intended execution settings; do not patch mode on the existing object. Some cloud settings also become pinned by an adopted immutable TrainingCapacity.

| status field | How to interpret it |
|---|---|
| phase / message / observedGeneration / observedAt | Current Run control state and freshness. Example phases include WaitingWorkload, PreparingCloud, Running and TransitionRequested; these are representative, not a complete enum. |
| workloadUID / selectedCluster / committedCluster | Bound source template identity, current scheduling selection and admitted execution member. Selection alone is not a start permit. |
| gpuShortage / shortageSince / cloudEligible | Observed shortage, its time anchor and whether cloud initial placement is eligible. |
| initialCapacityUID / activeAllocations | Capacity identity and the currently admitted allocation subset. |
| executionPermit | Run-issued cluster/workload/member-workload/Pod UID grant checked by the init helper. |
| initialCloudPolicy / resourcePolicyObservation | Initial and subsequent policy evidence; the latter contains decision and input/measurement receipts when available. |
| checkpoint | Coordinator-owned phase, intervalSeconds, policyEvidence and archiveEvidence. Scheduled is not durable completion. |
| activeTransition / lastVerifiedTransitionUID / policyRecovery | Transition identity and validated recovery timing used for later policy evaluation. |
| commonStep / trainingStartedAt / completionEvidence | Verified progress/start/completion observations. Completion does not prove model convergence or output durability. |

Source: [Run schema](https://github.com/GProjectdev/HybridSpotVM_ManagementSystem/blob/5489397fbfb642fe5f4cf82a7902adc2f8698e36/config/framework/trainingruns.yaml) · [reconcile loop](https://github.com/GProjectdev/HybridSpotVM_ManagementSystem/blob/5489397fbfb642fe5f4cf82a7902adc2f8698e36/internal/framework/run_controller.go) · [field-partitioned status writes](https://github.com/GProjectdev/HybridSpotVM_ManagementSystem/blob/5489397fbfb642fe5f4cf82a7902adc2f8698e36/internal/framework/run_status.go)

<a id="capacity"></a>

## 5. TrainingCapacity — owned cloud allocation intent

Run creates this child object and remains its spec writer. Capacity translates the spec into NodeProvision objects; it neither chooses the risk policy nor restores a model. Each allocation represents one VM request in the current framework path.

| Field | Meaning |
|---|---|
| spec.runRef / cluster / templateRef | Exact parent Run and target member/template; owner references are checked too. |
| spec.maxWorkers / deadline | Approved capacity/cleanup bounds. These identity/limit fields are immutable after creation. |
| spec.allocations[].name / market | Stable allocation name and spot or on-demand. Changing market requires another allocation, not rewriting the old one. |
| spec.allocations[].state | Prepare, Retain, Fence or Retire. Entries are retained as history; Retire is irreversible. |
| spec.allocations[].fenceOperationUID | Operation identity for a requested provider fence. |
| status.templateUID / templateSHA256 / templateJSON | Pinned immutable provisioning template and content. |
| status.allocations.<name> | Per-allocation market/phase, originUID, memberUID, instanceID, nodeName/nodeUID, interruption and fence/retirement receipts. |
| status.readyWorkers / phase | Qualified worker count and overall state. NodeProvision Ready is additionally checked against the actual Ready/schedulable GPU node. |

Capacity first creates a Karmada NodeProvision, records its origin UID and dispatch intent, and creates placement for the target member. It verifies the member copy and actual node before Ready. During retirement it requires the matching provider fence and member cleanup evidence. A disappearing API object without those receipts is CleanupUnconfirmed, not automatic success.

For four training ranks, four old workers plus four prepared replacement workers can require maxWorkers=8 temporarily. The limit includes preparing and unconfirmed retiring allocations; it is not the number of active training ranks. The framework also does not own unrelated member GPU nodes just because they exist.

Source: [Capacity schema](https://github.com/GProjectdev/HybridSpotVM_ManagementSystem/blob/5489397fbfb642fe5f4cf82a7902adc2f8698e36/config/framework/trainingcapacities.yaml) · [allocation reconciliation](https://github.com/GProjectdev/HybridSpotVM_ManagementSystem/blob/5489397fbfb642fe5f4cf82a7902adc2f8698e36/internal/framework/capacity_controller.go) · [fence authorization](https://github.com/GProjectdev/HybridSpotVM_ManagementSystem/blob/5489397fbfb642fe5f4cf82a7902adc2f8698e36/internal/framework/capacity_fence.go)

<a id="transition"></a>

## 6. TrainingTransition — one immutable transition operation

Run persists this object before target additions are applied to Capacity. It binds the intended transition to the current admitted training group. Transition spec is immutable; retries reconcile the same operation rather than replacing the source identities with whichever Pods happen to exist later.

| spec field | Meaning |
|---|---|
| runRef / workloadUID / executionID | Parent Run, Karmada workload and hash of the captured execution permit. |
| workloadTemplateSHA256 / worldSize | Workload template fingerprint and complete fixed group size. |
| mode | PlannedReplacement, Preemption or Failover. |
| sourceCluster / targetCluster / capacityRef | Exact source, approved cloud target and UID-bound Capacity. |
| sourcePods[] | One rank/podName/podUID/nodeName entry per rank; cloud sources also carry nodeProvisionRef name/UID/instanceID. |
| targetAllocations[] / addedAllocations[] / retireAllocations[] | Final target set, additive new Prepare entries, and old entries to retire after verification. Run consumes these intents. |
| triggerID / emergencyDeadline | Deduplicated trigger identity and bounded emergency window for interruption/failure handling. |

Transition checks exact target nodes, workload image/GPU/NFS preparation, and the source checkpoint boundary. PlannedReplacement requires a fresh checkpoint created after target preparation; it does not silently fall back to an old archive. Preemption/Failover can attempt bounded emergency checkpointing and later select a validated durable fallback when necessary.

Useful status fields: phase/message/observedGeneration/observedAt, targetReadyAt, checkpointSelection, checkpointRef, restoreRequestUID and completedAt. Representative phases include PreparingTarget, CheckpointRequired, Restoring, Prepared, AwaitingTrainingProgress, RetiringSource and Completed. Prepared permits the Run controller to consider release; it is not completed recovery. Completed additionally requires Run-verified progress and required source cleanup.

Source: [Transition schema](https://github.com/GProjectdev/HybridSpotVM_ManagementSystem/blob/5489397fbfb642fe5f4cf82a7902adc2f8698e36/config/framework/trainingtransitions.yaml) · [immutable identity contract](https://github.com/GProjectdev/HybridSpotVM_ManagementSystem/blob/5489397fbfb642fe5f4cf82a7902adc2f8698e36/internal/framework/transition_contract.go) · [Transition controller](https://github.com/GProjectdev/HybridSpotVM_ManagementSystem/blob/5489397fbfb642fe5f4cf82a7902adc2f8698e36/internal/framework/transition_controller.go) · [Run-side transition actuator](https://github.com/GProjectdev/HybridSpotVM_ManagementSystem/blob/5489397fbfb642fe5f4cf82a7902adc2f8698e36/internal/framework/run_transition.go)

<a id="risk"></a>

## 7. SpotRiskProfile — risk and price evidence

The user/operator creates the configuration. The Collector writes status; Run reads it for resource policy and Coordinator reads the risk portion for checkpoint timing. A higher risk forecast is a statistical input; an actual Spot notice is separately reported through NodeProvision.status.spot.

| spec fields | Purpose |
|---|---|
| provider / region / availabilityZone / instanceType | Bind evidence to a pool matching the provisioning template. |
| pollSeconds / maxAgeSeconds | Risk acquisition interval and accepted freshness. |
| endpoint / paperEstimator | Configured external risk/estimator source. SARIMA configuration includes feedEndpoint and window/seasonality settings. |
| collection.endpoint / datasetKey / credentialSecretRef | HTTPS collection service, dataset and bearer-token Secret reference for missing history. |
| collection.minSamples / minHistorySeconds / maxSampleAgeSeconds | Minimum valid dataset/history and accepted sample age. Service activation does not imply these are satisfied. |
| pricing.source / pollSeconds / maxAgeSeconds | source=aws enables direct periodic AWS pricing; default pricing poll/age 900/3600 seconds. |
| staticLambdaPerHour / trace | Explicit experimental/compatibility inputs; do not confuse with a naturally measured interruption rate. |

Read `status.ready`, `lambdaPerHour`, `observedAt`, `validUntil`, `source`, `reason/message/error` and collection status. Read prices separately: `status.prices.spotPricePerHour`, `onDemandPricePerHour`, ready/attempt/success/expiry/target evidence. Risk and price validity are independent; checkpoint adaptation does not require price readiness, while a new market decision does require acceptable prices.

In the default policy, the hourly group proxy λ and horizon H (in hours) produce uninterrupted probability exp(−λH). The code converts forecastSeconds to hours, compares that throughput proxy with alpha and later also evaluates valid measured group-loss evidence. It does not multiply this group hazard again by rank count or divide it by the trace probe size. Missing data is not λ=0. Collector polling every minute is also not a new hourly prediction every minute.

Source: [Risk schema](https://github.com/GProjectdev/HybridSpotVM_ManagementSystem/blob/5489397fbfb642fe5f4cf82a7902adc2f8698e36/config/crd/spotriskprofiles.yaml) · [collector status/data contracts](https://github.com/GProjectdev/HybridSpotVM_ManagementSystem/blob/5489397fbfb642fe5f4cf82a7902adc2f8698e36/internal/collector/inputs.go) · [default policy](https://github.com/GProjectdev/HybridSpotVM_ManagementSystem/blob/5489397fbfb642fe5f4cf82a7902adc2f8698e36/internal/policy/desai_group.go)

<a id="runtime"></a>

## 8. TrainingRuntime — how the system knows training is running

Run creates `<run-name>-runtime` in Karmada and propagates it to the selected member. Its spec contains workloadRef (apps/v1 StatefulSet name/UID), sourceCluster, expectedWorldSize, port (8298 by default) and container. The member controller writes observations; resource interpretation reflects/aggregates them into Karmada.

The observation path is concrete:

1. Resolve the actual member StatefulSet and its currently owned Pods.
2. For every expected rank, query `http://<PodIP>:<port>/runtime`.
3. Check HTTP/JSON validity, rank/world, timestamp, worker session and the current Pod/node identity.
4. Aggregate only a complete consistent world; preserve previous observations only when identities still match.
5. Run checks ResourceBinding selection, member workload/Pod identities, the origin of the runtime template and fresh all-rank progress before accepting Running.
6. Coordinator repeats the running/ownership/storage checks before enabling the schedule.

| status fields | Meaning |
|---|---|
| phase / readyRanks / worldSize / observedAt | Collection health, rank coverage and observation time. |
| workloadUID / memberWorkloadUID / observedTemplateUID | Karmada origin, actual member workload and propagated runtime-template identity. |
| globalStep / checkpointID / workerSession | Current common progress, checkpoint round identity and execution session. |
| pods[] | Per-Pod UID, node, rank, globalStep, previousGlobalStep, observation times, state and timing. |
| iterationMeasurement | Fresh optimizer-update-window-v1 measurements aggregated as max-rank-mean, with sample/step/session provenance. |
| checkpointProgress.commonStep / checkpointID / pods | Common saved step from matching rank receipts. This alone does not prove durable export. |
| completedRanks / pods[].completion | Explicit successful trainer exit evidence; not inferred from idle GPUs. |
| clusters[] | Reflected member snapshots in the Karmada-side object. |

<a id="economics"></a>

### 8.1 Where checkpoint step and recovery time come from

Checkpoint step originates in the FluidCR per-rank immutable-round receipt and is aggregated as TrainingRuntime.status.checkpointProgress.commonStep. Run additionally requires a matching owned durable FluidCRMigration archive and all-rank export evidence. A recent runtime step or a filename called latest is insufficient.

Recovery time is persisted in TrainingRun.status.policyRecovery after verified restore and current all-rank progress. It is the elapsed transition-request-to-progress proxy, including orchestration/preparation, not pure restore API time. Expected rework uses (current common step − saved common step) × valid measured iteration time. Without aligned, fresh checkpoint/runtime/recovery evidence, the cost condition stays unavailable and the initial risk/price condition remains in use.

Source: [Runtime schema](https://github.com/GProjectdev/HybridSpotVM_ManagementSystem/blob/5489397fbfb642fe5f4cf82a7902adc2f8698e36/config/crd/trainingruntimes.yaml) · [member HTTP collection](https://github.com/GProjectdev/HybridSpotVM_ManagementSystem/blob/5489397fbfb642fe5f4cf82a7902adc2f8698e36/internal/member/runtime.go) · [saved-step receipts](https://github.com/GProjectdev/HybridSpotVM_ManagementSystem/blob/5489397fbfb642fe5f4cf82a7902adc2f8698e36/internal/member/checkpoint_progress.go) · [Run observation gates](https://github.com/GProjectdev/HybridSpotVM_ManagementSystem/blob/5489397fbfb642fe5f4cf82a7902adc2f8698e36/internal/framework/observation.go) · [cost evidence](https://github.com/GProjectdev/HybridSpotVM_ManagementSystem/blob/5489397fbfb642fe5f4cf82a7902adc2f8698e36/internal/framework/group_economics.go)

<a id="backend"></a>

## 9. Checkpoint/restore and provisioning resources

<a id="fluidcr"></a>

### 9.1 FluidCRMigration: three roles of the same kind

Do not infer its role from the kind name alone.

- **Periodic schedule:** Coordinator creates `<run>-periodic` in Karmada with `spec.schedule.enabled/intervalSeconds`, workloadRef, container, ctrlPort and resume behavior. It is propagated to the current member.
- **Executable round:** the member engine creates scheduled children; Transition can create an owned one-off checkpoint request. The engine performs coordinated application save, kubelet/container checkpoint and durable artifact export.
- **Archive receipt:** Coordinator retains a validated member child as an owned Karmada archive object (`archive-<childUID>`). This is evidence, is not propagated, and does not request another checkpoint.

Inspect observedGeneration, phase, currentRun/lastSuccessfulCheckpoint references, and per-rank `status.pods[].checkpointID/podUID/rank/checkpointFiles[]`. Archive files carry sha256, durableRef and exportedAt. Schedule creation, application save acknowledgement, container archive creation and durable export are different milestones. Use one active checkpoint-controller owner; do not let the baseline FluidCR operator and the enhanced engine independently process the same request.

<a id="restore"></a>

### 9.2 RestoreRequest and RestorePlan

| Resource / fields | Producer and meaning |
|---|---|
| RestoreRequest | Transition creates the Karmada request and owns it. Restore management controller processes it. |
| spec.checkpointRef / workloadRef / trainingRuntimeRef | Exact checkpoint name/UID/generation/checkpointID, workload and runtime identities. |
| spec.sourceCluster / targetCluster / pods[] | Source/target member and complete rank mappings with archive hash/durable location. |
| spec.groupRestore | operationUID (Transition UID), sourceWorldUID, worldSize, sharedPVC, checkpointRoot and CURRENT sourcePods. Historical archive Pod UIDs are separate. |
| spec.sourceFenced / volumesReady | Inputs to the backend contract, not caller-controlled proof that arbitrary source/volume state is safe. Group execution obtains independent fencing and volume receipts. |
| RestorePlan | Restore management creates an immutable request-owned plan and propagates it to source and target (one member for same-cluster recovery). |
| RestorePlan.spec.requestUID / groupRestore / pods | Bind member execution to the exact request, operation and archive/node mappings. |
| Restore status: sourceFences / groupControl / verification | Source deletion/fence receipts, prepare/resume Job and NFS identity, and final verified checkpoint/progress evidence. |

The backend fences the source world, prepares exact archives/nodes and publishes Prepared evidence. Run then permits target placement/execution. After resume, the backend requires a complete exact-UID runtime world and two increasing samples observed after resume before Verified. Run independently checks progress before old capacity retirement. An unreachable source cannot be treated as fenced merely because its cluster is NotReady.

<a id="provisioning"></a>

### 9.3 NodeProvision and NodeProvisionNetConfig

NodeProvision is the one-VM instruction, not the training-policy resource. Capacity creates its Karmada template and selects a member; the provisioning controller there calls the cloud API and performs bootstrap/join. Main spec fields are netConfigName, provider, networkMode, hardwareType, region, instanceType, marketType, credentialsRef, awsConfig and, when authorized, fence. Capacity uses allocation markets `spot`/`on-demand`; NodeProvision uses `Spot`/`OnDemand`.

Read `status.phase`, `instanceId`, `nodeName`, `memberUID`, `spot` and `fence`. `spec.fence.operationUID/instanceID` must match `status.fence` and its observedGeneration. Spot Watcher identifies its NodeProvision and EC2 instance before updating atRisk, signalType, eventID, notice/interruption time and heartbeat in status.spot. Capacity copies this evidence into its allocation receipts, which Run consumes.

NodeProvisionNetConfig is operator-managed member configuration selected explicitly by spec.netConfigName. Its main groups are clusterName, VPNRange, VPNServerPublicConfig and softwareConfig (Kubernetes/runtime/GPU/NFS prerequisites). Credential references and server configuration must match the intended cluster; a VM in AWS can belong to onpre1 if joined there. Do not infer membership from its provider location.

<a id="volumes"></a>

### 9.4 PVMetadata and PVMigration: distinguish the active path

PVMetadata carries workloadRef/sourceCluster and observed PV/PVC identity, including workloadUID, collectedAt, volumes and member snapshots. PVMigration references metadataRef, sourceCluster, targetCluster, optional ResourceBinding and sourceFenced, and sourcePVC→targetPVC mappings. Its status records observedGeneration, phase, planHash and Work/binding receipts. It coordinates retained shared-NFS metadata/binding; it does not copy arbitrary cloud-disk data or restore training.

**Current TrainingTransition does not create PVMigration for every transition.** Its `sharedVolume` check requires source and target PVCs to be already Bound with reciprocal PV/PVC UID references and the same writable NFS server/path. It reports blocked preparation when these conditions fail. The separate PV orchestration path remains in the related system and older placement-controller code. Do not draw an unconditional Transition→PVMigration creation arrow or assume equal PVC names establish storage continuity.

<a id="walkthroughs"></a>

## 10. Follow the objects through a job

<a id="initial"></a>

### 10.1 A runs on-premise; B arrives when GPUs are busy

1. The user prepares A’s StatefulSet/service/storage and an Execute TrainingRun. Run supplies native Karmada placement conditions and runtime registration.
2. Karmada dispatches A; the Pod gate waits for its exact permit; the runtime path confirms all ranks. Coordinator enables the periodic FluidCR schedule only after Running/identity/storage checks.
3. B is submitted later as another StatefulSet + Run. Run records confirmed shortage and the waiting/preparation schedule.
4. When cloud preparation is needed and risk/prices/template are valid, Run creates TrainingCapacity. Capacity dispatches NodeProvision objects; the provider creates qualified GPU workers.
5. Run decides initial eligibility, Karmada applies placement and exact target Pods receive execution permission. If on-premise capacity becomes usable before cloud commitment, Run can keep B on-premise and retire unused owned cloud allocations.

<a id="replacement"></a>

### 10.2 Risk changes and a market replacement is needed

1. Collector writes current risk and independent price evidence to SpotRiskProfile.
2. Run records resourcePolicyObservation; Coordinator independently reevaluates checkpoint timing. A changed interval alone does not create a VM transition.
3. If the deployed market must change, Run creates immutable TrainingTransition before adding its new allocations to Capacity.
4. Capacity prepares target VMs. Transition runs image/GPU/NFS checks and requests a fresh planned checkpoint, then RestoreRequest.
5. The restore system prepares the fenced group; Run validates Prepared evidence, changes placement and issues target permits.
6. After Verified plus fresh all-rank progress, Run requests old allocations Retire. Capacity/provider clean them up; Transition confirms completion.

<a id="failure"></a>

### 10.3 Actual interruption or on-premise failure

Spot Watcher → member NodeProvision.status.spot → Capacity allocation evidence → Run trigger → TrainingTransition(mode=Preemption). Confirmed on-premise failure with failover enabled produces mode=Failover. Both use bounded checkpoint/fallback selection and the restore/fencing gates described above. A failure signal does not itself authorize target execution or deletion of arbitrary source nodes. External onpremise capacity is not automatically provider-owned.

<a id="inspection"></a>

## 11. How to inspect one operation

Use kubeconfigs appropriate to each API. These commands inspect objects only; namespace/run names are examples. Begin with Run, follow its Capacity/Transition references and UIDs, then inspect the matching member objects. In a Karmada status, use the selected cluster’s snapshot rather than an unrelated historical member entry.

```bash
kubectl --kubeconfig="$KARMADA_KUBECONFIG" -n training-system get trainingruns.training.dcnlab.com training-b -o yaml
kubectl --kubeconfig="$KARMADA_KUBECONFIG" -n training-system get trainingcapacities.training.dcnlab.com -o yaml
kubectl --kubeconfig="$KARMADA_KUBECONFIG" -n training-system get trainingtransitions.training.dcnlab.com -o yaml
kubectl --kubeconfig="$KARMADA_KUBECONFIG" -n training-system get spotriskprofiles.training.dcnlab.com -o yaml
kubectl --kubeconfig="$KARMADA_KUBECONFIG" -n training-system get trainingruntimes.training.dcnlab.com training-b-runtime -o yaml
kubectl --kubeconfig="$KARMADA_KUBECONFIG" -n training-system get restorerequests.migration.dcnlab.com
```

```bash
kubectl --kubeconfig="$AWS_KUBECONFIG" -n training-system get nodeprovisions.ml.dcn.ssu.ac.kr -o yaml
kubectl --kubeconfig="$AWS_KUBECONFIG" -n training-system get fluidcrmigrations.fluidcr.dcnlab.com -o yaml
kubectl --kubeconfig="$AWS_KUBECONFIG" -n training-system get restoreplans.migration.dcnlab.com -o yaml
kubectl --kubeconfig="$AWS_KUBECONFIG" -n training-system get trainingruntimes.training.dcnlab.com -o yaml
```

For each checkpoint/restore, match Run UID, Transition UID, request/plan UID, template/member generation, current and historical Pod identities, checkpointID, archive hash/durableRef and post-resume observations. `TrainingRun.status.checkpoint.phase=Scheduled`, `NodeProvision.status.phase=Ready`, `RestorePlan.status.phase=Prepared` and `RestoreRequest.status.phase=Verified` describe different facts. Do not manually set a status to make the next stage proceed.

<a id="limits"></a>

## 12. Legacy APIs, backend customization and limits

The repository also retains **NodeRequest**, **SpotReplacement** and **SpotRecovery** CRDs for earlier control paths; **TrainingPolicy** appears in historical material. These are not additional user steps required by the current TrainingRun workflow. Do not submit overlapping old/new requests for one workload or run two controller generations with ownership over the same operation.

| Legacy kind | Role in the earlier path |
|---|---|
| NodeRequest | Earlier user input combining workload/resource-policy requirements; see config/crd/noderequests.yaml and archived v6 documents. |
| SpotReplacement | Immutable same-cluster replacement operation with old/replacement NodeProvision references, desired market and partial checkpoint/restore mappings. |
| SpotRecovery | Ties the earlier interruption/cleanup operation to its RestoreRequest, checkpoint and old NodeProvision identities. |

TrainingRun accepts worldSize up to 128 in its schema, while the reviewed restore backend validates full-group worldSize up to 64. Schema acceptance is therefore not a claim that all accepted sizes are supported end to end. Resource limits, full-group identity, shared writable NFS and compatible GPU/runtime requirements still apply.

**The current checkpoint/restore path is customized for FluidCR. Another backend requires customization**, covering runtime telemetry, coordinated per-rank save and common step, immutable/durable artifacts, restore/resume execution and all-rank verification. Preserve source fencing and UID ownership. An application model-state restart is not automatically equivalent to CRIU process restore. See the [backend customization guide](../usage/system-guide.md#11-customizing-for-a-checkpointrestore-system-other-than-fluidcr).

<a id="sources"></a>

## 13. Where to read the source

Core framework source links above are pinned to the reviewed commit. External references below use the dependency revisions recorded in the usage guide. My_FluidCR was inspected locally because the connector could not read its repository; access to its links may require separate permissions.

- [Provider API](https://github.com/GProjectdev/PublicCloud-VM-Provisioner_test/blob/4e788ee434e58b70b4438f77d1d4d2ef625a7fc1/api/ml/v1alpha1/nodeprovision_types.go)
- [Network/bootstrap API](https://github.com/GProjectdev/PublicCloud-VM-Provisioner_test/blob/4e788ee434e58b70b4438f77d1d4d2ef625a7fc1/api/ml/v1alpha1/nodeprovisionnetconfig_types.go)
- [FluidCR runtime contract](https://github.com/GProjectdev/My_FluidCR/blob/f8f74b3506435ef860372574ef89c750d785c3e3/docs/training-runtime-contract.md)
- [Extended FluidCRMigration API](https://github.com/GProjectdev/Stateful-Migration-Operator-with-PV/blob/c894c327d69b308fac9ef3d567de8f22ca23c544/api/fluidcr/v1alpha1/fluidcrmigration_types.go)
- [Restore APIs](https://github.com/GProjectdev/Stateful-Migration-Operator-with-PV/blob/c894c327d69b308fac9ef3d567de8f22ca23c544/api/v1alpha1/types.go)
- [Full-group contract and validation](https://github.com/GProjectdev/Stateful-Migration-Operator-with-PV/blob/c894c327d69b308fac9ef3d567de8f22ca23c544/api/v1alpha1/group.go)
- [Full-group execution guide](https://github.com/GProjectdev/Stateful-Migration-Operator-with-PV/blob/c894c327d69b308fac9ef3d567de8f22ca23c544/docs/group-restore-execution.md)
- [PV metadata API](https://github.com/GProjectdev/Karmada_with_PVMigration/blob/b1f5ffe03d4761cab4c8cbaab0a55f85abe1e629/api/v1alpha1/pvmetadata_types.go)
- [PV migration API](https://github.com/GProjectdev/Karmada_with_PVMigration/blob/b1f5ffe03d4761cab4c8cbaab0a55f85abe1e629/api/v1alpha1/pvmigration_types.go)

Additional framework paths: [native placement](https://github.com/GProjectdev/HybridSpotVM_ManagementSystem/blob/5489397fbfb642fe5f4cf82a7902adc2f8698e36/internal/framework/run_controller.go) · [cloud node placement overrides](https://github.com/GProjectdev/HybridSpotVM_ManagementSystem/blob/5489397fbfb642fe5f4cf82a7902adc2f8698e36/internal/framework/cloud_placement.go) · [target storage/image/GPU checks](https://github.com/GProjectdev/HybridSpotVM_ManagementSystem/blob/5489397fbfb642fe5f4cf82a7902adc2f8698e36/internal/framework/transition_preparation.go) · [checkpoint archive publication](https://github.com/GProjectdev/HybridSpotVM_ManagementSystem/blob/5489397fbfb642fe5f4cf82a7902adc2f8698e36/internal/framework/checkpoint_archive.go) · [checkpoint cost measurements](https://github.com/GProjectdev/HybridSpotVM_ManagementSystem/blob/5489397fbfb642fe5f4cf82a7902adc2f8698e36/internal/framework/checkpoint_cost.go) · [execution grants](https://github.com/GProjectdev/HybridSpotVM_ManagementSystem/blob/5489397fbfb642fe5f4cf82a7902adc2f8698e36/internal/framework/execution_gate.go)
