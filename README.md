# Hybrid Training Framework

[English](README.md) | [한국어](README.ko.md)

An on-premise-first framework for distributed GPU training across Kubernetes
member clusters managed by Karmada. It decides **when public-cloud GPUs are
needed**, prepares capacity, and coordinates checkpointing, VM replacement and
recovery with the training workload.

## What it does

- Uses on-premise GPUs first. If they are busy, considers the allowed waiting
  time and cloud preparation time before preparing cloud workers.
- Uses valid Spot-risk and price information to select cloud capacity and
  coordinate checkpoint timing.
- Prepares replacement workers and restores training from a verified checkpoint
  before releasing old resources.
- Supports explicitly enabled failover with source fencing and verification of
  progress across the restored DDP group.

Karmada performs cluster selection and resource propagation. This framework
provides training-specific decisions and recovery coordination; it does not
replace Kubernetes or require a fork of upstream Karmada.

## Start here

- [Documentation index and historical archive](docs/README.md)
- [Components, CRDs and control flow](docs/reference/components-and-crds.md)

- **[Complete system and repository usage guide](docs/usage/system-guide.md)**:
  architecture, dependencies, repository setup, user resources, workflows,
  status checks and customization.
- **[한국어 전체 안내](docs/usage/system-guide.ko.md)**
- **[Reviewed repository versions](docs/usage/versions.json)**
- [Historical v6 / NodeRequest README](README.legacy-v6.md)

### Which branch should I use?

The TrainingRun-based implementation reviewed by this guide is on
[`feat/onprem-first-training-controllers-20261126`](https://github.com/GProjectdev/HybridSpotVM_ManagementSystem/tree/feat/onprem-first-training-controllers-20261126),
at commit `95123f06c4647d489671978121416d006a99d306`.
The default branch also contains older NodeRequest-based code and installation
material. Publishing this guide does **not** merge the newer controller code
into `main`. Use the reviewed branch/commit and matching dependencies when
following the TrainingRun workflow.

The previous `scripts/install-system.py` is not a complete installer for the
current TrainingRun controller set. Start with the guide's prerequisites and
installation order instead of combining older manifests with newer images.

## Controllers and responsibilities

| Component | Responsibility |
|---|---|
| TrainingRun Controller | Reads user requirements, placement/runtime observations, risk and prices; decides when to prepare cloud resources or change capacity. |
| TrainingCapacity Controller | Obtains, retains, fences and retires the requested VM allocations through the provisioning system. |
| TrainingTransition Controller | Sequences replacement/recovery, checkpoint selection and restore handoff; enforces completion gates. |
| Checkpoint Coordinator | Determines checkpoint timing and requests saves using user settings and valid runtime/risk/cost information. |
| Spot Risk Collector | Obtains risk data, requests missing availability history and periodically retrieves cloud prices when configured. |
| TrainingRuntime Controller | Collects per-rank training progress and checkpoint evidence from member Pods. |
| Spot Watcher | Reports AWS Spot interruption notices from Spot nodes. |
| Execution gate helper | Prevents a training Pod from starting without its current Pod-UID-bound execution grant. |

Capacity answers “are the requested workers ready?”; Transition answers “can
this training group safely move and can its old resources be released?”
Preparing new VMs alone does not authorize deleting the old training group.

## Related repositories

| Repository | Role and how to use it |
|---|---|
| [HybridSpotVM_ManagementSystem](https://github.com/GProjectdev/HybridSpotVM_ManagementSystem) | The coordinating framework. Read the current policy/workflow documents, install its CRDs/controllers and submit StatefulSet + TrainingRun requests. |
| [PublicCloud-VM-Provisioner_test](https://github.com/GProjectdev/PublicCloud-VM-Provisioner_test) | Resource provisioning and management. Configure AWS/network/join/runtime prerequisites; TrainingCapacity submits per-VM NodeProvision requests. |
| [My_FluidCR](https://github.com/GProjectdev/My_FluidCR) | Training launcher/runtime hooks, injection, distributed checkpoint and resume support. Prepare matching payload/webhook/group-control images and compatible node runtimes. |
| [Stateful-Migration-Operator-with-PV](https://github.com/GProjectdev/Stateful-Migration-Operator-with-PV) | Checkpoint/restore execution. Deploy management/member controllers, artifact handling, admission and RestoreRequest/RestorePlan support. |
| [Karmada_with_PVMigration](https://github.com/GProjectdev/Karmada_with_PVMigration) | Shared-volume coordination. Configure PV/PVC metadata and binding evidence for retained shared NFS storage; it is not a Karmada replacement. |

Use the **branch and commit for each repository in
[the version record](docs/usage/versions.json)**, rather than assuming all `main`
branches form a compatible release. My_FluidCR could not be read through the
GitHub connector during this review; its documented revision was inspected from
the local checkout. Access to that repository may be required separately.

### Setup and user workflow

1. Prepare Karmada, registered member clusters, network connectivity, shared
   storage and compatible GPU/checkpoint runtimes.
2. Install the provisioning, volume, FluidCR and restore dependencies with clear
   controller ownership, then the current framework CRDs and controllers.
3. Configure risk/pricing access and reviewed provisioning templates.
4. Prepare the training image, dataset access, PVCs, DDP service and StatefulSet
   with FluidCR and execution-gate requirements before dispatch.
5. Submit the StatefulSet and TrainingRun to the Karmada API. Begin with
   observation-only configuration; enable execution/cloud/failover deliberately.
6. Inspect controller-owned capacity, transition, runtime and restore evidence.
   Pod Ready alone does not establish successful training or recovery.

The guide includes an observation-only TrainingRun example and read-only status
commands. VM creation requires a configured cloud target, valid credentials,
capacity limits and an absolute stop deadline. Suspending a Run does not stop
already-running training or terminate its VMs.

## FluidCR dependency and other checkpoint/restore systems

**The current checkpoint/restore integration is tailored to FluidCR. Using
another checkpoint/restore system requires customization.** Changing only an
image or a resource name is insufficient; there is no general backend switch
that makes arbitrary systems compatible.

The integration must provide compatible runtime/progress information,
coordinated all-rank checkpoint requests, durable artifact metadata, restore and
resume execution, source fencing, and verified post-restore progress. Either
implement a compatibility layer or adapt the affected controllers and resource
contracts. See [customization requirements](docs/usage/system-guide.md#11-customizing-for-a-checkpointrestore-system-other-than-fluidcr).

## Current policy and scope

The default `desai-group-v2` policy selects a whole-group Spot or On-Demand
configuration using valid risk and price information. Initially it uses the
risk/throughput condition; recovery-cost conditions are added only when valid
observations exist. It is not an automatic mixed Spot/OD optimizer or a GPU-count
autoscaler. Checkpoint timing adapts the research idea to the current synchronous
backend rather than implementing the paper's asynchronous GPU-to-DRAM mechanism.

Availability collection is under `tools/availability/` on the reviewed framework
branch. A data request does not itself authorize paid GPU probes. Read the full
guide for data-validity rules, API boundaries, cleanup and verification.
