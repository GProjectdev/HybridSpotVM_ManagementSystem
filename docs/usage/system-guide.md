[English](system-guide.md) | [한국어](system-guide.ko.md)

# Hybrid Training Framework: System Overview and Repository Usage Guide

Source review: 16 December 2026. English is the primary version; the Korean file is a corresponding translation. This guide describes the reviewed TrainingRun implementation and its dependencies. See section 2 for the source branches; do not assume the default branch contains all reviewed implementation code.

## 1. What is this system?

The framework manages distributed GPU training across on-premise and public-cloud Kubernetes member clusters under Karmada. Its main purpose is to decide when cloud GPUs are needed and coordinate their use with checkpointing and recovery. It extends workload placement with training-aware resource preparation and recovery control.

- On-premise first: use existing local GPUs when available. When resources are insufficient, compare the allowed waiting time with cloud preparation time and prepare cloud capacity when necessary.

- Risk-aware cloud operation: use valid Spot-risk and price information to choose Spot or On-Demand capacity and adjust checkpoint timing when measurements support adaptation.

- Coordinated recovery: prepare replacement capacity, select a restorable checkpoint, prevent the old training group from continuing, and verify progress on the restored group before releasing old resources.

Karmada remains responsible for cluster selection and resource propagation. Cloud provisioning, checkpoint/restore execution, and persistent-volume coordination are supplied by the related repositories. The framework connects these capabilities; it does not replace Kubernetes or Karmada.

The current checkpoint/restore integration is tailored to FluidCR and the associated recovery controllers. Another checkpoint/restore system requires customization of the request, artifact, restore, and verification paths. Replacing only an image or a resource name is insufficient.

## 2. Repositories and the versions to read

Several GitHub default-branch READMEs describe the earlier NodeRequest-based system. The inspected TrainingRun-based implementation is on the branches listed below. Read each repository at the corresponding branch or pinned commit. A repository name or a shared v7.0 tag alone does not establish compatibility between components.

### HybridSpotVM_ManagementSystem

https://github.com/GProjectdev/HybridSpotVM_ManagementSystem

Reviewed branch: feat/onprem-first-training-controllers-20261126
Reviewed commit: 95123f06c4647d489671978121416d006a99d306

https://github.com/GProjectdev/HybridSpotVM_ManagementSystem/tree/95123f06c4647d489671978121416d006a99d306

### PublicCloud-VM-Provisioner_test

https://github.com/GProjectdev/PublicCloud-VM-Provisioner_test

Reviewed branch: fix/explicit-netconfig-selection-20261126
Reviewed commit: 4e788ee434e58b70b4438f77d1d4d2ef625a7fc1

https://github.com/GProjectdev/PublicCloud-VM-Provisioner_test/tree/4e788ee434e58b70b4438f77d1d4d2ef625a7fc1

### My_FluidCR

https://github.com/GProjectdev/My_FluidCR

Reviewed branch: feat/framework-completion-20261126
Reviewed commit: f8f74b3506435ef860372574ef89c750d785c3e3

https://github.com/GProjectdev/My_FluidCR/tree/f8f74b3506435ef860372574ef89c750d785c3e3

### Stateful-Migration-Operator-with-PV

https://github.com/GProjectdev/Stateful-Migration-Operator-with-PV

Reviewed branch: fix/durable-checkpoint-staging-20261126
Reviewed commit: c894c327d69b308fac9ef3d567de8f22ca23c544

https://github.com/GProjectdev/Stateful-Migration-Operator-with-PV/tree/c894c327d69b308fac9ef3d567de8f22ca23c544

### Karmada_with_PVMigration

https://github.com/GProjectdev/Karmada_with_PVMigration

Reviewed branch: main
Reviewed commit: b1f5ffe03d4761cab4c8cbaab0a55f85abe1e629

https://github.com/GProjectdev/Karmada_with_PVMigration/tree/b1f5ffe03d4761cab4c8cbaab0a55f85abe1e629

GitHub documentation was read for the framework, provisioner, restore system, and PV system. My_FluidCR returned 404 through the connected GitHub tool, so its description is based on the local checkout identified above. This does not establish whether that repository is private, unavailable, or inaccessible to the connector.

For example, obtain the reviewed framework branch and pin its commit as follows. Use the corresponding branch and commit above for the other repositories. Clone into a new directory rather than overwriting a checkout with local changes.

```bash
git clone --branch feat/onprem-first-training-controllers-20261126 https://github.com/GProjectdev/HybridSpotVM_ManagementSystem.git hybrid-training-reviewed
git -C hybrid-training-reviewed checkout --detach 95123f06c4647d489671978121416d006a99d306
```

## 3. Which component does what?

### Management cluster and Karmada API

Management controllers can run as Pods in the management Kubernetes cluster while reconciling objects in the Karmada API server. The hosting cluster and the API being controlled are separate concepts. Member controllers reconcile member-local objects and report the evidence consumed by management.

- TrainingRun Controller: Reads the training request, workload placement and runtime observations, risk, and prices. Decides whether to wait, prepare cloud GPUs, or change resource composition. Creates and coordinates child requests.

- TrainingCapacity Controller: Reconciles requested VM allocations through the resource provisioning system. Tracks preparation, retention, fencing and retirement. Does not choose the learning policy or perform restore.

- TrainingTransition Controller: Orders a replacement or recovery operation: target preparation, checkpoint selection/request, restore handoff, and completion gates. Does not itself implement the cloud provider API.

- Checkpoint Coordinator: Uses user settings, runtime information, valid risk, and measured checkpoint costs to decide when to request checkpointing. The framework binary is training-run-checkpoint-coordinator.

- Spot Risk Collector: Obtains risk/estimator data, requests missing availability data from the configured service, and periodically fetches AWS prices when enabled. Publishes independently dated risk and price status in SpotRiskProfile. Its binary is public-cloud-vm-collector.

- Karmada: Applies ordered ClusterAffinities and propagation rules, selects a member cluster, and propagates resources. The framework supplies placement conditions and recovery gates.

### Member clusters

- TrainingRuntime Controller: queries the in-Pod runtime endpoint and records rank identity, progress, checkpoint identity and timing. A Ready Pod alone is not proof that all DDP ranks are training.

- Resource provisioning system: creates and joins GPU VMs and reports readiness or interruption/fencing information. It is used primarily on the public-cloud member; a separate target configuration can support validation workers joined to another member.

- Checkpoint/restore and volume systems: execute checkpointing, export durable artifacts, prepare storage and restore targets, and report verified results.

- Spot Watcher: runs on Spot nodes, observes AWS interruption notices through IMDSv2, and reports them into the provisioning/control path. The execution-gate helper separately prevents a training Pod from starting without its current Pod-UID-bound grant.

Capacity and Transition are separate because “obtain these VMs” and “safely move this training group” have different completion conditions. Capacity can prepare new VMs while the old group continues; Transition waits for checkpoint, fencing, and restore evidence before retirement is authorized. Adding capacity therefore does not mean that old VMs can immediately be deleted.

## 4. How to use each repository

### 4.1 HybridSpotVM_ManagementSystem — the coordinating framework

Start with docs/releases/v7.0-policy-release.txt and docs/releases/workflow-update-20261204.txt on the reviewed branch. The current API schemas are in config/framework/ for TrainingRun, TrainingCapacity and TrainingTransition, and config/crd/ for TrainingRuntime and SpotRiskProfile. The key implementation directories are internal/framework/, internal/member/ and internal/policy/.

Use scripts/build-v7.sh to build the eight current binaries as separate container images. It archives committed inputs only; commit reviewed code before building a release. The unqualified v7.0 alias represents the TrainingRun Controller, not every controller in one container. Other components have component-specific tags, and deployed manifests must select the matching binary image.

```bash
# Run from the reviewed framework checkout; build only.
export IMAGE_REPOSITORY=registry.example.org/team/hybrid-training
export IMAGE_TAG=v7.0
export RELEASE_OUTPUT=/tmp/hybrid-training-release
PUSH_IMAGES=0 bash scripts/build-v7.sh
```

PUSH_IMAGES=1 additionally publishes images to the selected registry. For reproducible deployment, record image digests alongside commit IDs. The legacy scripts/install-system.py and earlier management manifests are not a complete installer for the current TrainingRun framework. Configure the current controller Deployments, RBAC, credentials and CRDs as one reviewed deployment set rather than treating the older installer as sufficient.

### 4.2 PublicCloud-VM-Provisioner_test — resource provisioning and lifecycle

This repository turns a NodeProvision request into a VM, bootstrap/network configuration, Kubernetes node join and GPU readiness checks. NodeProvisionNetConfig identifies the network/bootstrap configuration. These are implementation resource names; the general role is resource provisioning and management. TrainingCapacity normally creates the VM requests for framework-managed jobs.

Read docs/pre-deployment-preparation-guide.md, docs/aws-seoul-g5-spot-guide.md, docs/aws-seoul-g5-ondemand-guide.md, docs/node-software-guide.md and the WireGuard setup guide. Configure AWS identity, AMI, subnet, security groups, exact AZ/type, Kubernetes join access, and an explicitly selected network configuration before enabling provisioning. Some examples use g5.xlarge; change them deliberately when using g5.2xlarge.

Its Makefile supports CRD installation and controller deployment, with build/push targets accepting CONTAINER_TOOL=buildah. Select the intended member kubeconfig before running install/deploy targets. Deleting an owned NodeProvision invokes VM cleanup through its finalizer; do not remove that finalizer to bypass a failed cleanup. The provider does not independently decide training policy or silently turn a failed Spot request into an On-Demand request.

### 4.3 My_FluidCR — training-side checkpoint/restore support

FluidCR supplies the training launcher/runtime hooks, in-Pod control API, admission injection and distributed checkpoint/resume support used by this integration. Start with README.md, docs/ddp-kubernetes-experiment-guide.md, docs/training-runtime-contract.md, docs/full-group-prepare.md and docs/group-control-cli.md in the reviewed checkout.

Prepare matching payload/webhook and group-control images and the compatible node runtime. A standalone pip installation does not install the Kubernetes operators or make a node capable of restoring GPU process state. The documented runtime path requires compatible CRIU and CRI-O support; verify GPU driver, CUDA, NCCL and runtime compatibility for both source and destination.

Enable injection on the intended namespace and set the workload opt-in annotations before Pods are created. The current annotations include fluidcr.dcnlab.com/inject, fluidcr.dcnlab.com/container and fluidcr.dcnlab.com/checkpoint-claim. Configure rank/world information, a shared checkpoint mount and a distinct per-Pod checkpoint path. Existing Pods need recreation to receive admission-time injection. A training entry point commonly uses fluidcr-launcher python -u train.py.

### 4.4 Stateful-Migration-Operator-with-PV — checkpoint and restore execution

This is the multi-cluster restore execution system used by the framework. It manages checkpoint execution/artifact handling and RestoreRequest/RestorePlan workflows, including source fencing, target preparation, admission and resume. Read docs/group-restore-execution.md first, then docs/e2-checkpoint-publication.md, docs/runtime-installation.md and docs/crio-cdi-restore.md.

Install the appropriate CRDs on Karmada and members, the management/member controllers, resource interpreters, webhooks, artifact components and the trusted group-control image. RestoreRequest is a Karmada-side request; RestorePlan is propagated to the source and target, or to one member for same-cluster replacement. Use the current full-group contract rather than treating older manual archive examples as an automatic end-to-end procedure.

Select one active checkpoint controller for FluidCRMigration. The baseline FluidCR operator and the enhanced checkpoint controller must not both reconcile the same requests independently. Keep the FluidCR payload/injection functions while assigning checkpoint execution ownership explicitly.

### 4.5 Karmada_with_PVMigration — shared-volume coordination

Despite the repository name, the current implementation is a separate persistent-volume migration/coordination system, not a requirement to replace upstream Karmada. It uses PVMetadata and PVMigration to discover source volume metadata and coordinate target PV/PVC binding evidence. Read docs/deployment.md and docs/hybridspotvm-integration.md.

Deploy management and member components, their CRDs, Karmada RBAC and resource interpretation configuration. The supported integrated path uses retained shared NFS storage: source and destination must refer to the same underlying NFS server and export path. It does not copy arbitrary storage data between clouds. PVMigration Completed is storage evidence, not proof that training has restored or resumed.

## 5. Environment preparation and installation order

First prepare a management Kubernetes cluster, upstream Karmada, registered on-premise/cloud members, network reachability, shared writable storage and compatible GPU runtimes. WireGuard is needed where the chosen topology requires it; a VM located in AWS may still belong to the on-premise member if it was joined there. Query the Kubernetes API of the member it actually joined.

- Order 1 — infrastructure: member registration, DNS/rendezvous connectivity, NFS, GPU drivers/device plugins, and the restore-capable runtime.

- Order 2 — execution dependencies: provisioner with reviewed credentials/network configuration; volume coordination; FluidCR payload/injection; checkpoint and restore controllers with unambiguous ownership.

- Order 3 — framework: install its current CRDs and controller deployments with the correct Karmada/member access. Configure risk data, pricing, runtime access and execution gates before admitting a paid training run.

Use separate kubeconfigs for the management host, Karmada, on-premise member and cloud member. Paths below are placeholders; do not copy private credentials into a repository. Match member kubeconfig filenames to the exact Karmada cluster names.

```bash
export MGMT_KUBECONFIG=/secure/management.kubeconfig
export KARMADA_KUBECONFIG=/secure/karmada.kubeconfig
export ONPRE1_KUBECONFIG=/secure/members/onpre1.kubeconfig
export AWS_KUBECONFIG=/secure/members/aws1.kubeconfig

kubectl --kubeconfig="$KARMADA_KUBECONFIG" get clusters
kubectl --kubeconfig="$ONPRE1_KUBECONFIG" get nodes
kubectl --kubeconfig="$AWS_KUBECONFIG" get nodes
```

For management framework deployments, set KUBECONFIG to the Karmada credential, TRAINING_NAMESPACE to the training namespace and POD_NAMESPACE to the controller hosting namespace used for leader election. Controllers requiring member observations use TRAINING_MEMBER_KUBECONFIG_DIR, an absolute directory containing <cluster-name>.kubeconfig files. Configure TRAINING_GATE_IMAGE and TRAINING_GATE_CREDENTIAL_SECRET for the Run controller execution gate. Mount scoped credentials and grant the necessary API permissions; a Pod running on management does not automatically have Karmada/member authority.

## 6. What the user submits

The operator prepares cluster-wide infrastructure and provisioning templates. The training user submits the workload and its operating requirements. Normally the user does not create or edit the controller-owned TrainingCapacity, TrainingTransition or TrainingRuntime status.

- Prepare the namespace, application image, dataset/model access, shared checkpoint PVCs, GPU requests, headless service and DDP rendezvous settings. These must be usable on each eligible member.

- For cloud use, select a reviewed immutable provisioning template ConfigMap (nodeProvisionSpec.json) and a SpotRiskProfile matching the intended region/AZ/instance type. The template is deployment-specific, not a place to embed cloud access keys.

- Create the StatefulSet and TrainingRun in the same namespace on the Karmada API, with FluidCR opt-in and execution-gate requirements prepared before dispatch. Avoid a conflicting broad PropagationPolicy that dispatches the workload before the framework owns its placement.

Important TrainingRun inputs are workloadRef, onPremiseCluster, worldSize, waiting/preparation time, checkpointSeconds, checkpointMode, resourcePolicy, cloud permission/target/template/profile/capacity limit/deadline, and the separate failover opt-in. The world size must match the intended DDP workload. Cloud maxWorkers includes temporary overlap capacity; it is not the number of active ranks.

The following is an observation-only request shape, not a complete installation or a runnable training workload. The named StatefulSet must already exist. Observe mode does not authorize provisioning or placement mutations; creating the example cannot prove that execution works.

```yaml
apiVersion: training.dcnlab.com/v1alpha1
kind: TrainingRun
metadata:
  name: training-b
  namespace: training-system
spec:
  workloadRef:
    name: trainer-b
  onPremiseCluster: onpre1
  worldSize: 4
  waitSeconds: 600
  preparationSeconds: 600
  checkpointSeconds: 1800
  checkpointMode: Adaptive
  container: trainer
  mode: Observe
  failover:
    enabled: false
  resourcePolicy:
    method: desai-group-v2
    alpha: 0.8
    forecastSeconds: 3600
    onDemandSeconds: 3600
  cloud:
    allowed: false
```

For approved cloud execution, create a new reviewed Run with mode=Execute and executionGate=true from the outset, and supply cloud.allowed, cluster, templateRef, riskProfileRef, maxWorkers and an absolute RFC3339 deadline. Mode and executionGate are immutable: do not patch the existing Observe example into Execute. A 4-rank full replacement can require 8 owned workers temporarily (4 old + 4 prepared); account quotas must also include unrelated usage. Enable failover separately when that behavior is desired. Review these settings with the actual workload and controller deployment. See the [component and CRD reference](../reference/components-and-crds.md#trainingrun) for field ownership and immutable inputs.

Do not confuse TrainingRun operating requirements with Karmada PropagationPolicy. TrainingRun expresses training intent and lifecycle constraints; Karmada policy expresses placement and propagation. The framework connects the two.

## 7. Main operating workflows

### 7.1 On-premise placement and cloud overflow

For job A, Karmada places the workload on the on-premise member under the generated placement conditions. TrainingRuntime collects fresh observations for all ranks. Periodic checkpointing starts from valid running/progress evidence, not merely StatefulSet creation or Ready replicas.

If job B is submitted later and the on-premise member lacks GPUs, the Run controller observes the shortage and schedules preparation relative to the allowed waiting time. Capacity prepares the requested cloud workers. Cloud becomes eligible when the waiting condition and actual readiness are satisfied. If on-premise resources become usable before cloud execution is committed, the workload can remain on-premise and unused owned cloud capacity is canceled/returned.

### 7.2 Risk update and planned replacement

The Collector updates profile evidence; Run reevaluates resource choice and Coordinator reevaluates checkpoint timing. If replacement is needed, the Run/Transition/Capacity controllers coordinate target allocations and the restore request. New capacity is prepared before the old group is retired. The restore system verifies the source barrier and target preparation; Karmada dispatch follows the permitted placement conditions. Old resources are released only after the required target verification.

### 7.3 Actual interruption or on-premise failure

A Spot interruption notice or confirmed workload failure enters the recovery path. A warning may permit a bounded emergency checkpoint attempt; a lost node may require the latest already durable checkpoint. Target readiness does not substitute for source fencing. If an unreachable on-premise source cannot be safely fenced with the available mechanism, recovery must remain blocked rather than assuming the old processes are gone.

After restoration, verify the complete target world with the expected checkpoint and exact Pod identities. The full-group restore contract requires two increasing runtime samples observed after resume before RestoreRequest becomes Verified. Pod Running, RestorePlan Prepared and PVMigration Completed describe different intermediate facts.

## 8. Risk, pricing and checkpoint policy

The current default method is desai-group-v2. It treats the supplied hazard as a group-level hourly rate and applies a Poisson model over the configured horizon. It uses the probability of uninterrupted operation as a throughput proxy and compares it with alpha. This is a risk-based approximation, not a direct measurement of end-to-end training throughput. The default horizon is one hour and alpha is 0.8.

Initially, when recovery-cost evidence is missing, use the risk/throughput condition with valid pricing. After current durable-checkpoint, iteration-time and verified recovery observations become available, also evaluate expected loss against On-Demand residence cost. Missing recovery duration is not replaced with zero. The current default chooses an all-Spot or all-On-Demand group; older mixed-composition methods remain explicit compatibility options. Do not describe the default as an automatic mixed Spot/OD optimizer or GPU-count autoscaler.

There is no extra rank-count multiplication or division by the trace probe size in this group-risk path. The configured profile must therefore carry the intended group-proxy interpretation. For checkpoint adaptation, measured synchronous save/export costs are balanced against expected rework within the user interval and safety limits. This adapts the research idea to the implemented synchronous backend; it is not the paper's asynchronous GPU-to-DRAM implementation.

On-premise, all-On-Demand and Fixed checkpoint mode use the user interval subject to the system ceiling. Spot adaptive mode begins with the user interval until valid save/copy measurements exist; missing or invalid risk invokes a conservative bounded interval. Profile polling, price polling and hazard prediction have different clocks: typical profile polling is 60 seconds, AWS pricing polling is 900 seconds, and an hourly forecast changes at the estimator's hourly updates. Polling every minute does not mean a new hourly risk is generated every minute.

## 9. Availability collection and external data requests

The collection service is in the framework repository at tools/availability/, not a sixth independent repository. Read tools/availability/README.txt and config/samples/11-spot-risk-profile-collected.yaml. The Collector can issue an idempotent data request to a configured HTTPS service; the service, worker and watchdog manage the bounded collection job separately.

Configure the collection endpoint, datasetKey, authentication Secret reference and history/validity requirements, plus the estimator feed. Data must pass dataset and estimator-evidence checks before the risk profile is usable. The sample requests four weeks of history; simply enabling the service or collecting a few short probes does not satisfy that requirement.

A data request is not permission to create paid GPUs. Allowed pools, quotas, budget, deadlines and probe limits belong to the server-side operating contract. The current backend includes Seoul g5.2xlarge probes; generalizing the framework does not make that backend portable without configuration/development.

Preserve raw responses and classify quota, permission, configuration, timeout and capacity outcomes separately. Successfully obtaining three VMs is a lower-bound observation, not proof that AWS had exactly three available. Missing/censored observations must not become zero availability or fabricated preemption events. Pricing comes from the configured cloud API path independently of this availability dataset.

## 10. Checking operation and stopping safely

The following commands only inspect objects. Substitute the real namespace and workload names. First inspect Karmada-side requests and placement, then member-side VM/Pod/runtime evidence. A controller Deployment being Available proves the process is running, not that a GPU recovery operation succeeded.

```bash
kubectl --kubeconfig="$KARMADA_KUBECONFIG" -n training-system get trainingruns.training.dcnlab.com
kubectl --kubeconfig="$KARMADA_KUBECONFIG" -n training-system get trainingcapacities.training.dcnlab.com
kubectl --kubeconfig="$KARMADA_KUBECONFIG" -n training-system get trainingtransitions.training.dcnlab.com
kubectl --kubeconfig="$KARMADA_KUBECONFIG" -n training-system get spotriskprofiles.training.dcnlab.com
kubectl --kubeconfig="$KARMADA_KUBECONFIG" -n training-system get resourcebindings.work.karmada.io
kubectl --kubeconfig="$AWS_KUBECONFIG" -n training-system get nodeprovisions.ml.dcn.ssu.ac.kr
kubectl --kubeconfig="$AWS_KUBECONFIG" -n training-system get trainingruntimes.training.dcnlab.com
kubectl --kubeconfig="$AWS_KUBECONFIG" -n training-system get pods -o wide
```

For a particular operation, inspect -o yaml on TrainingRun, TrainingTransition, FluidCRMigration, RestoreRequest and RestorePlan. Match the run/operation UID, observed generation, source and target Pod UIDs, checkpoint ID, archive hashes/durable references, fencing receipts and fresh rank progress. Check the exact current operation rather than accepting an older Completed object with a familiar name.

To inspect the training endpoint, port-forward one Pod on its actual member and request GET /runtime (default port 8298). Repeat for all ranks, or inspect the aggregated TrainingRuntime. Never equate an HTTP checkpoint request being accepted with durable archive publication.

```bash
# Terminal 1, while the selected training Pod exists:
kubectl --kubeconfig="$AWS_KUBECONFIG" -n training-system port-forward pod/trainer-b-0 18298:8298
# Terminal 2:
curl --fail http://127.0.0.1:18298/runtime
```

suspend:true pauses new framework control/checkpoint actions; it does not stop an already running workload or terminate VMs. For an actual stop, follow the Run/controller cleanup contract, verify owned VM and request termination, and preserve checkpoint/data PVCs according to retention policy. Do not delete an entire namespace or remove finalizers as a shortcut. Investigate cleanup failures before starting another allocation.

## 11. Customizing for a checkpoint/restore system other than FluidCR

Customization is required. The current integration assumes FluidCR-specific control endpoints, checkpoint resource/status conventions, artifact metadata, distributed pause/resume behavior and restore verification. No general backend-selection switch that makes arbitrary systems compatible was identified in the inspected implementation.

- Training observation: Provide rank/world identity, current step, timing, checkpoint identity and fresh post-resume progress. Adapt TrainingRuntime collection if the replacement exposes a different protocol.

- Checkpoint request and completion: Map Coordinator/Transition requests to the new backend. Define an idempotent operation ID, coordinated all-rank save, success/failure, timeout and durable completion evidence.

- Artifacts and storage: Map checkpoint step, producer identity, manifest, hash, location and durability. Prove that the target can read the same completed checkpoint for the whole group.

- Restore execution: Replace FluidCR/CRIU-specific preparation, injection, archive restore and resume behavior as needed. An application-checkpoint backend requires explicit model, optimizer, RNG, data-position and distributed initialization handling.

- Safety and verification: Preserve UID-bound ownership, source fencing, target admission gates and all-rank post-restore progress checks. Do not manufacture Verified status from a backend accepted/success response alone.

- Measurements and failures: Publish save/export durations, checkpoint step and recovery timing with clear units and timestamps. Exercise partial failure, retry, stale checkpoint, missing artifact and cleanup behavior.

Two implementation strategies are possible. A compatibility layer can preserve the framework-facing contracts and translate them to the new backend, or the relevant controllers/CRDs can be changed to consume a new contract directly. These are engineering options, not pre-existing plug-ins. Select the approach after mapping the new backend's capabilities to the requirements above.

In practical terms, inspect internal/framework/checkpoint*, internal/framework/transition_controller.go, internal/member/runtime.go and the checkpoint/restore operators, together with the FluidCR runtime/group-control contracts. Validate normal periodic save, planned replacement, interruption recovery and cross-cluster failover independently. Reusing the high-level orchestration does not by itself validate the replacement backend.

## 12. Recommended reading and evidence boundaries

Read this guide for the overall model; then the framework policy/workflow release documents; then the provider setup guide; then the FluidCR runtime/group-control and full-group restore contracts; finally the PV integration guide. Keep a release record of all five repository commits, container digests, CRD versions, runtime versions and deployment configuration.

The reviewed source commits are recorded in [versions.json](versions.json). This is source-based documentation, not a certification of the images currently running in a cluster. Documentation updates do not deploy controllers or create cloud resources.
