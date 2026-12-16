[English](components-and-crds.md) | [한국어](components-and-crds.ko.md) · [문서 목차](../README.ko.md)

<a id="overview"></a>

# 컴포넌트·CRD와 제어 흐름

현재 구현된 TrainingRun 흐름을 기준으로 실행되는 구성요소, API 객체, 생성·갱신 주체와 하나의 학습 작업이 시스템을 거치는 과정을 설명한다. [전체 사용 안내](../usage/system-guide.ko.md)와 함께 읽는다.

프레임워크 확인 소스: `feat/onprem-first-training-controllers-20261126`의 `5489397fbfb642fe5f4cf82a7902adc2f8698e36`(2026-12-16). 다른 리포지토리는 [versions.json](../usage/versions.json)의 버전이다. `main`에도 문서를 게시하지만 해당 구현 전체가 기본 브랜치에 있다는 뜻은 아니다. 현재 클러스터 상태가 아니라 코드의 동작을 설명한다.

읽는 순서: [용어](#terms) → [컴포넌트](#components) → [리소스 목록](#inventory) → [TrainingRun](#trainingrun) → [Capacity](#capacity) → [Transition](#transition) → [위험 정보](#risk) → [실행 정보](#runtime) → [저장·복원](#backend) → [동작 예시](#walkthroughs) → [확인 방법](#inspection).

<a id="terms"></a>

## 1. 먼저 구분해야 할 네 가지

| 용어 | 의미 |
|---|---|
| Component / controller | API 객체를 관측하고 자신이 담당하는 필드·동작을 처리하는 실행 프로세스이다. 보조 프로그램이나 라이브러리가 모두 컨트롤러인 것은 아니다. |
| CRD | API Server에 설치하는 타입 정의이다. 예를 들어 TrainingRun의 스키마이다. CRD 설치만으로 컨트롤러가 실행되지는 않는다. |
| CR | 해당 타입의 실제 객체이다. 예를 들어 TrainingRun/training-b이며 사용자 또는 컨트롤러가 생성한다. |
| spec / status | spec은 요구한 상태·의도이고 status는 관측한 상태·증거이다. spec이 접수되었다고 작업이 완료된 것은 아니다. |

`metadata.uid`는 객체의 특정 생성 이력을 식별한다. 같은 이름으로 다시 생성해도 다른 객체이다. `metadata.generation`은 요구 상태의 버전이고 `status.observedGeneration`은 확인한 버전이다. `metadata.resourceVersion`은 동시 갱신 충돌을 제어한다. Karmada 원본과 Member 복사본의 UID는 다르므로 원본 Template과 Member 객체의 식별 정보를 각각 확인한다.

<a id="components"></a>

## 2. 컴포넌트와 실제 담당 범위

관리 컨트롤러는 Management Kubernetes에서 실행되지만 Karmada 인증으로 Karmada 객체를 제어한다. Member 컨트롤러는 Member API를 사용한다. 컨트롤러 Pod의 실행 위치와 제어 대상 API를 구분한다.

| 구성요소 / 실행 파일 | 실행 위치 / API | 읽는 정보 | 쓰는 정보·동작 |
|---|---|---|---|
| TrainingRun Controller<br>`training-run-controller` | Management → Karmada | TrainingRun, StatefulSet, Capacity·Transition·Runtime 증거, 위험·가격 | `status.checkpoint` 이외의 Run 상태, 하위 CR spec, 배치·실행 허가 |
| TrainingCapacity Controller<br>`training-capacity-controller` | Management → Karmada + Member 조회 | TrainingCapacity, 허용된 Run·Template, Member NodeProvision·Node | Capacity 상태, 소유 NodeProvision 생성·실행 차단·삭제·전파 |
| TrainingTransition Controller<br>`training-transition-controller` | Management → Karmada + Member 조회 | TrainingTransition, Run, 자원 준비·저장·복원 증거 | Transition 상태, 대상 점검 Job, 전환용 Checkpoint·RestoreRequest |
| Checkpoint Coordinator<br>`training-run-checkpoint-coordinator` | Management → Karmada + Member 조회 | TrainingRun, 현재 Runtime, 위험, 실제 Spot 구성, 저장 비용 | `TrainingRun.status.checkpoint`, 소유 FluidCRMigration Schedule·Archive 증거 |
| Spot Risk Collector<br>`public-cloud-vm-collector` | Management → Karmada + 외부 API | SpotRiskProfile 설정, 가용성·예측 서비스, AWS 가격 | SpotRiskProfile 상태, 중복 실행을 방지하는 외부 자료 요청 |
| TrainingRuntime Controller<br>`training-runtime-controller` | 각 학습 Member | TrainingRuntime, 실제 StatefulSet·Pod, HTTP `/runtime` 응답 | Member TrainingRuntime 상태 → Karmada 반영·집계 |
| Spot Watcher<br>`spot-watcher` | Spot Node | AWS IMDSv2 알림, 해당 NodeProvision 식별 정보 | Member `NodeProvision.status.spot` |
| Execution Gate 보조 프로그램<br>`training-execution-gate` | 학습 Pod의 Init Container | 정확한 Pod UID, Run의 실행 허가 | 조건 충족 시 학습 시작 허용. VM 제어 컨트롤러는 아님 |

외부 자원 생성·관리, Checkpoint/Restore, 볼륨 시스템에는 각각 관리·Member 컨트롤러가 있다. FluidCR은 Pod 내부 Launcher·제어 Endpoint와 Group-Control 도구도 제공한다. Karmada Scheduler·Controller와 Kubernetes StatefulSet·Job Controller는 기존 리소스의 담당 기능을 수행한다. 가용성 수집은 `tools/availability/`의 별도 스크립트·서비스이며 이 프레임워크의 새 CRD가 아니다.

다음 그림은 논리적 연결이다. Member로 보내는 리소스는 설정된 Karmada 전파 경로를 거친다. 관리 컨트롤러가 모든 Member Pod를 직접 생성하는 의미는 아니다.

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

### 2.1 Run·Capacity·Transition의 중요한 제어 경계

“Transition이 교체를 관리한다”는 상위 설명이지 모든 API 변경을 Transition이 수행한다는 뜻은 아니다. 현재 Run은 대상 자원 추가 **전에** 변경 불가능한 전환 의도를 생성한다. 이후 Run이 그 의도에 따라 Capacity·배치·실행 허가를 변경한다. Transition은 대상 준비를 점검하고 저장·복원을 요청하며 진행 상태를 기록한다. Capacity는 요청된 VM 수명주기 작업을 실행한다.

| 동작 | 현재 실제 갱신·실행 주체 |
|---|---|
| Create TrainingTransition | TrainingRun Controller |
| Append target allocations / request source retirement | TrainingRun Controller가 TrainingCapacity.spec.allocations 갱신 |
| Create VM / report qualified node | Capacity가 NodeProvision 생성·전파 → 자원 생성·관리 시스템 |
| Request transition checkpoint and RestoreRequest | TrainingTransition Controller |
| Change workload placement / issue target execution permit | TrainingRun Controller가 Backend Prepared·출발지 실행 차단 증거 확인 후 처리 |
| Verify restored training | 복원 시스템 검증 후 Run이 현재 전체 Rank의 진전을 별도 확인 |
| Retire old VM allocations | Run이 Retire 요청 → Capacity·자원 생성 시스템이 실행 |
| Complete TrainingTransition | Transition Controller가 복원·Run 증거·필요한 정리를 확인 |

Transition은 임의의 Capacity 변경을 가로막는 Admission Interceptor가 아니다. 소유권·변경 불가 규약, Run의 처리 순서와 증거 검증으로 안전 조건을 구현한다. 현재 코드는 전환 제어를 Run과 Transition에 나누어 두며 전환 전체 상태 머신을 Transition에만 넣은 구조는 아니다.

내부 모듈은 Reconcile 안에서 호출하는 함수들이다. Run은 `ObserveWorkload`, `transitionTrigger`, `reconcileTransitionIntent`와 완료·배치 함수를 사용한다. Capacity는 자원·Template·실행 차단 검사를, Transition은 `prepareTargets`, `ensureTransitionCheckpoint`와 Archive·복원 검사를 수행한다. 이 함수들이 별도 배포되는 컨트롤러인 것은 아니다.

Run은 일반 Run 상태를, Coordinator는 `TrainingRun.status.checkpoint`를 별도로 담당한다. Run의 상태 갱신은 충돌 제어 과정에서 해당 필드를 보존한다. 하나의 객체에서 담당 필드를 구분한 규약이며 두 컨트롤러가 status 전체를 각각 덮어쓰는 방식은 아니다.

<a id="inventory"></a>

## 3. 리소스 목록: 누가 무엇을 생성하는가?

아래 프로젝트 리소스는 Namespace 범위를 사용한다. 프레임워크의 주요 5종은 `training.dcnlab.com/v1alpha1`이다. 전파로 생성되는 Member 복사본과 Karmada 원본의 생성은 구분한다.

| Kind | 현재 흐름의 일반적 생성 주체 | 사용 API | 목적 |
|---|---|---|---|
| TrainingRun | 사용자 | Karmada | 학습 요구·수명주기 |
| SpotRiskProfile | 사용자·운영자 | Karmada | 위험·가격 입력 설정과 관측 증거 |
| TrainingCapacity | Run Controller | Karmada | 소유 클라우드 자원 요청 |
| TrainingTransition | Run Controller | Karmada | 하나의 변경 불가 교체·복구 작업 |
| TrainingRuntime | Run Controller | Karmada → 선택 Member | 전체 Rank 실행 관측 |
| NodeProvision | Capacity Controller | Karmada → Cloud Member | VM 한 대의 수명주기 |
| NodeProvisionNetConfig | 운영자 | 자원 생성 대상 Member | 네트워크·Join·소프트웨어 설정 |
| FluidCRMigration | Coordinator·Transition·Member 저장 엔진 | 역할에 따라 Karmada·Member | 저장 Schedule·개별 저장·보존 Archive 증거 |
| RestoreRequest | Transition Controller | Karmada | 검증되는 그룹 복원 요청 |
| RestorePlan | 복원 관리 컨트롤러 | Karmada → 출발지·목적지 Member | Member 복원 실행 계획 |
| PVMetadata | 해당 Workload를 선택한 볼륨 관리 컨트롤러 | Karmada → 출발지 Member | 출발지 PV·PVC 정보 수집 |
| PVMigration | 볼륨·배치 조율 경로 또는 운영자 | Karmada, 볼륨 시스템이 실행 | 해당 경로 사용 시 대상 PV·PVC 바인딩 조율 |

외부 API Group은 NodeProvision·NodeProvisionNetConfig가 `ml.dcn.ssu.ac.kr/v1alpha1`, FluidCRMigration이 `fluidcr.dcnlab.com/v1alpha1`, RestoreRequest·RestorePlan·PVMetadata·PVMigration이 `migration.dcnlab.com/v1alpha1`이다. 서로 다른 저장소가 migration API Group을 공유하지만 설치하는 Kind는 다르다.

사용자는 Kubernetes 기본 StatefulSet·Service·ConfigMap·PVC도 준비한다. Cluster, PropagationPolicy, OverridePolicy, ResourceBinding, Work와 Resource Interpreter API는 Karmada의 기능이며 이 프레임워크가 새로 만든 CRD가 아니다. 일반 사용자는 컨트롤러 소유 하위 spec이나 status를 직접 수정하지 않는다.

| 기존 리소스 | 프레임워크에서 사용하는 방식 |
|---|---|
| StatefulSet / Service / PVC | StatefulSet에 replicas·이미지·학습 명령·GPU Requests·Limits를 정의한다. Service는 DDP 통신 주소, PVC는 데이터·Checkpoint 저장소를 제공한다. |
| PropagationPolicy | 리소스 Template과 순서가 있는 placement.clusterAffinities를 지정한다. 단일 Cluster Spread 조건으로 한 DDP 그룹을 하나의 Member에 둔다. |
| OverridePolicy | 사용자 Workload Template을 중복 생성하지 않고 Cloud용 Workload·Node 배치 변경을 적용한다. |
| ResourceBinding / Work | Karmada의 선택 Cluster와 전파 리소스 기록이다. 별도 Scheduler로 대체하지 않고 관측하여 사용한다. |
| ResourceInterpreterCustomization | 사용자 리소스의 Health·상태 반영·집계를 정의하며 Member Runtime·복원 증거도 반영한다. |

Karmada의 소유 관계도 함께 보면 이해하기 쉽다. Run은 Capacity·Runtime·Transition과 주기 저장·Archive 객체를, Capacity는 NodeProvision 원본을, Transition은 저장·RestoreRequest·대상 점검 Job을 소유한다. 복원 관리 컨트롤러는 Request 소유의 RestorePlan을 만든다. 전파된 Member 객체는 이름 일치뿐 아니라 원본 Template과 Member UID도 확인해야 한다.

<a id="trainingrun"></a>

## 4. TrainingRun — 사용자의 학습 실행 요청

Run은 요청을 읽고 정책·배치·수명주기를 조율한다. 같은 Namespace에 참조 StatefulSet이 있어야 하며 replicas는 worldSize와 같아야 한다. GPU 요구, 이미지와 학습 명령은 StatefulSet에 둔다. TrainingRun 내부에 학습 Template을 중복 정의하지 않는다.

| spec 필드 | 의미와 현재 동작 |
|---|---|
| workloadRef.name / uid | StatefulSet 식별 정보. name 필수이며 uid로 특정 객체를 고정할 수 있다. |
| onPremiseCluster / worldSize | 등록된 온프레미스 Cluster와 고정 DDP Rank 수. |
| mode | Observe(API 기본값) 또는 Execute. Observe는 배치·자원·저장 실행을 변경하지 않는다. 생성 후 변경 불가. |
| waitSeconds / preparationSeconds | 온프레미스 대기 허용시간과 클라우드 준비 선행시간. 기본 600/600초이며 확인된 부족 시점을 기준으로 준비한다. |
| checkpointSeconds / checkpointMode | 요구 저장 주기와 Adaptive·Fixed 방식. 실제 주기는 3600초 운영 상한과 증거 조건의 영향을 받는다. |
| runtimePort / container | Runtime Endpoint Port(기본 8298), 학습 Container 식별 정보. |
| executionGate | UID 기반 Init Container 실행 제어. Cloud Execute에 필요하며 생성 후 변경 불가. |
| suspend | 새 제어·저장 작업을 멈춘다. 기존 학습·자원은 유지하며 종료시각·정리 조건은 별도로 적용된다. |
| completionPolicy | 기본 Retain. AllRanksSucceeded는 증거 기반 완료·정리를 활성화하며 Gate·Container 설정이 필요하다. 변경 불가. |
| resourcePolicy.method | 기본 desai-group-v2. 다른 명명된 방식은 명시적 호환 선택이다. |
| resourcePolicy.alpha / forecastSeconds | 처리율 대리지표 기준(기본 0.8), 판단 구간(기본 3600초). |
| resourcePolicy.onDemandSeconds / recoveryMaxAgeSeconds | OD 유지시간과 복구 증거 유효기간. 모두 기본 3600초. |
| resourcePolicy.minOnDemand / fixedOnDemand | 기본 정책은 필수 OD 하한이 있으면 전체 OD를 선택한다. fixedOnDemand는 명시적 고정 구성이지 자동 최적화가 아니다. |
| cloud.allowed / cluster | 클라우드 사용 허용과 온프레미스와 구분되는 등록 대상 Member. |
| cloud.templateRef / riskProfileRef | Immutable 자원 생성 Template ConfigMap과 대상이 맞는 SpotRiskProfile. Template 키는 nodeProvisionSpec.json. |
| cloud.maxWorkers / deadline | 교체 중 중복·정리 미확인 자원을 포함한 소유 Worker 상한과 RFC3339 절대 종료시각. |
| cloud.runtimeClassName | 생략하면 Workload의 Runtime 선택을 유지하고 빈 문자열이면 Member 기본 Runtime을 사용한다. |
| failover.enabled / failureGraceSeconds / restartThreshold | 별도 Failover 허용과 확인 조건. 기본 false·60초·Restart 3회. 클라우드 자원 부족 대응 허용과 구분한다. |

Run에서 workloadRef, onPremiseCluster, worldSize, mode, executionGate, completionPolicy는 변경할 수 없다. Observe에서 Execute로 전환하려면 의도한 실행 설정의 새 Run을 제출한다. 기존 객체의 mode를 Patch하지 않는다. 일부 Cloud 조건도 생성된 변경 불가 TrainingCapacity에 고정된다.

| status 필드 | 확인할 의미 |
|---|---|
| phase / message / observedGeneration / observedAt | 현재 Run 제어 상태와 최신성. WaitingWorkload·PreparingCloud·Running·TransitionRequested 등은 대표 값이며 전체 Enum 목록은 아니다. |
| workloadUID / selectedCluster / committedCluster | 고정한 원본 Template, 현재 선택 Cluster, 실제 실행을 허용한 Member. 선택만으로 실행 허가가 되지는 않는다. |
| gpuShortage / shortageSince / cloudEligible | 관측한 GPU 부족, 대기 기준시각과 초기 Cloud 배치 허용 상태. |
| initialCapacityUID / activeAllocations | Capacity 식별 정보와 현재 실행을 허용한 자원 목록. |
| executionPermit | Init 보조 프로그램이 확인하는 Cluster·Workload·Member Workload·Pod UID 기반 실행 허가. |
| initialCloudPolicy / resourcePolicyObservation | 초기·이후 정책 증거. 후자에는 확보된 경우 decision과 입력·측정 증거가 들어간다. |
| checkpoint | Coordinator의 phase·intervalSeconds·policyEvidence·archiveEvidence. Scheduled가 저장 완료는 아니다. |
| activeTransition / lastVerifiedTransitionUID / policyRecovery | 전환 식별 정보와 이후 정책 평가에 사용할 검증된 복구시간. |
| commonStep / trainingStartedAt / completionEvidence | 확인한 진전·시작·완료 관측. 완료가 모델 수렴이나 출력 내구성을 증명하지는 않는다. |

Source: [Run schema](https://github.com/GProjectdev/HybridSpotVM_ManagementSystem/blob/5489397fbfb642fe5f4cf82a7902adc2f8698e36/config/framework/trainingruns.yaml) · [reconcile loop](https://github.com/GProjectdev/HybridSpotVM_ManagementSystem/blob/5489397fbfb642fe5f4cf82a7902adc2f8698e36/internal/framework/run_controller.go) · [field-partitioned status writes](https://github.com/GProjectdev/HybridSpotVM_ManagementSystem/blob/5489397fbfb642fe5f4cf82a7902adc2f8698e36/internal/framework/run_status.go)

<a id="capacity"></a>

## 5. TrainingCapacity — 소유 클라우드 자원 요청

Run이 하위 객체로 생성하고 spec을 갱신한다. Capacity는 해당 spec을 NodeProvision으로 바꾸며 위험 정책을 선택하거나 모델을 복원하지 않는다. 현재 경로의 Allocation 하나는 VM 요청 한 개에 해당한다.

| 필드 | 의미 |
|---|---|
| spec.runRef / cluster / templateRef | 정확한 상위 Run·대상 Member·Template이며 Owner Reference도 검사한다. |
| spec.maxWorkers / deadline | 허용 자원·정리 조건. 이 식별·상한 필드는 생성 후 변경 불가. |
| spec.allocations[].name / market | 고정 자원 이름과 spot·on-demand. 시장 변경은 기존 항목 수정이 아니라 새 항목으로 처리한다. |
| spec.allocations[].state | Prepare·Retain·Fence·Retire. 이력을 위해 항목을 유지하며 Retire는 되돌릴 수 없다. |
| spec.allocations[].fenceOperationUID | 요청한 Provider 실행 차단의 Operation 식별 정보. |
| status.templateUID / templateSHA256 / templateJSON | 고정한 Immutable 자원 생성 Template 식별 정보·내용. |
| status.allocations.<name> | 자원별 Market·Phase, originUID·memberUID·instanceID·nodeName·nodeUID, 선점·실행 차단·정리 증거. |
| status.readyWorkers / phase | 사용 가능 Worker 수와 전체 상태. NodeProvision Ready 외에도 실제 Node의 Ready·스케줄 가능·GPU 상태를 확인한다. |

Capacity는 Karmada NodeProvision을 만들고 원본 UID·전파 의도를 기록한 뒤 대상 Member의 배치 정책을 생성한다. Member 복사본과 실제 Node를 확인한 뒤 Ready로 보고한다. 반환 시에는 일치하는 Provider 실행 차단과 Member 정리 증거가 필요하다. 이러한 증거 없이 API 객체가 사라진 경우 CleanupUnconfirmed이며 자동 성공이 아니다.

4-Rank 학습을 전체 교체하면 기존 4대와 준비 4대로 일시적으로 maxWorkers=8이 필요할 수 있다. 준비 중·반환 미확인 자원도 상한에 포함되며 활성 학습 Rank 수를 뜻하지 않는다. Member에 있다는 이유만으로 외부 GPU Node까지 프레임워크가 소유하는 것은 아니다.

Source: [Capacity schema](https://github.com/GProjectdev/HybridSpotVM_ManagementSystem/blob/5489397fbfb642fe5f4cf82a7902adc2f8698e36/config/framework/trainingcapacities.yaml) · [allocation reconciliation](https://github.com/GProjectdev/HybridSpotVM_ManagementSystem/blob/5489397fbfb642fe5f4cf82a7902adc2f8698e36/internal/framework/capacity_controller.go) · [fence authorization](https://github.com/GProjectdev/HybridSpotVM_ManagementSystem/blob/5489397fbfb642fe5f4cf82a7902adc2f8698e36/internal/framework/capacity_fence.go)

<a id="transition"></a>

## 6. TrainingTransition — 하나의 변경 불가 전환 작업

Run은 Capacity에 대상 항목을 추가하기 전에 이 객체를 보존한다. 현재 실행 허가를 받은 학습 그룹과 전환 의도를 연결한다. Transition spec 전체는 변경 불가이며 재시도 시 나중에 보이는 임의의 Pod로 출발지 정보를 바꾸지 않고 동일 작업을 처리한다.

| spec 필드 | 의미 |
|---|---|
| runRef / workloadUID / executionID | 상위 Run, Karmada Workload, 확보한 실행 허가의 Hash. |
| workloadTemplateSHA256 / worldSize | Workload Template 지문과 전체 고정 그룹 크기. |
| mode | PlannedReplacement·Preemption·Failover. |
| sourceCluster / targetCluster / capacityRef | 정확한 출발지·허용 Cloud 목적지와 UID 기반 Capacity. |
| sourcePods[] | Rank마다 rank·podName·podUID·nodeName을 기록한다. Cloud 출발지는 nodeProvisionRef의 이름·UID·instanceID도 포함한다. |
| targetAllocations[] / addedAllocations[] / retireAllocations[] | 최종 대상, 새 Prepare 항목, 검증 후 반환할 기존 항목이다. Run이 해당 의도를 적용한다. |
| triggerID / emergencyDeadline | 중복 방지 Trigger 식별 정보와 선점·장애 대응의 제한된 긴급 처리시간. |

Transition은 정확한 대상 Node, 이미지·GPU·NFS 준비와 출발지 저장 경계를 확인한다. PlannedReplacement에는 대상 준비 후 새로 생성한 Checkpoint가 필요하며 오래된 Archive로 임의 대체하지 않는다. Preemption·Failover는 제한된 긴급 저장을 시도하고 필요한 경우 유효한 Durable Archive를 선택할 수 있다.

주요 상태는 phase·message·observedGeneration·observedAt, targetReadyAt, checkpointSelection, checkpointRef, restoreRequestUID, completedAt이다. 대표 Phase는 PreparingTarget·CheckpointRequired·Restoring·Prepared·AwaitingTrainingProgress·RetiringSource·Completed이다. Prepared는 Run이 실행 허용을 검토할 조건이며 복구 완료가 아니다. Completed에는 Run이 확인한 진전과 필요한 출발지 정리가 추가로 요구된다.

Source: [Transition schema](https://github.com/GProjectdev/HybridSpotVM_ManagementSystem/blob/5489397fbfb642fe5f4cf82a7902adc2f8698e36/config/framework/trainingtransitions.yaml) · [immutable identity contract](https://github.com/GProjectdev/HybridSpotVM_ManagementSystem/blob/5489397fbfb642fe5f4cf82a7902adc2f8698e36/internal/framework/transition_contract.go) · [Transition controller](https://github.com/GProjectdev/HybridSpotVM_ManagementSystem/blob/5489397fbfb642fe5f4cf82a7902adc2f8698e36/internal/framework/transition_controller.go) · [Run-side transition actuator](https://github.com/GProjectdev/HybridSpotVM_ManagementSystem/blob/5489397fbfb642fe5f4cf82a7902adc2f8698e36/internal/framework/run_transition.go)

<a id="risk"></a>

## 7. SpotRiskProfile — 위험·가격 증거

사용자·운영자가 설정을 생성하고 Collector가 상태를 쓴다. Run은 자원 정책에, Coordinator는 저장 주기를 위해 위험 부분을 읽는다. 위험 예측 상승은 통계적 입력이고 실제 Spot 알림은 별도로 NodeProvision.status.spot 경로에서 보고한다.

| spec 필드 | 목적 |
|---|---|
| provider / region / availabilityZone / instanceType | 자원 생성 Template과 일치하는 Pool에 증거를 연결한다. |
| pollSeconds / maxAgeSeconds | 위험 정보 조회 주기와 허용 최신성. |
| endpoint / paperEstimator | 외부 위험·예측 자료 공급 경로. SARIMA는 feedEndpoint와 Window·계절성 설정 등을 사용한다. |
| collection.endpoint / datasetKey / credentialSecretRef | 자료 부족 시 사용할 HTTPS 수집 서비스·Dataset·Bearer Token Secret 참조. |
| collection.minSamples / minHistorySeconds / maxSampleAgeSeconds | 최소 유효 표본·자료 기간·표본 유효기간. 서비스가 켜졌다고 충족되는 것은 아니다. |
| pricing.source / pollSeconds / maxAgeSeconds | source=aws로 AWS 가격 주기 조회를 사용한다. 가격 조회·유효기간 기본값은 900/3600초. |
| staticLambdaPerHour / trace | 명시적 실험·호환 입력. 자연 발생한 선점율 측정과 혼동하지 않는다. |

`status.ready`, `lambdaPerHour`, `observedAt`, `validUntil`, `source`, `reason·message·error`와 수집 상태를 확인한다. 가격은 `status.prices.spotPricePerHour`, `onDemandPricePerHour`, ready·조회·성공·만료·대상 증거를 별도로 본다. 위험·가격의 유효성은 구분한다. 저장 주기 조정에는 가격 준비가 필요하지 않지만 새 시장 선택에는 유효한 가격이 필요하다.

기본 정책은 시간당 그룹 대리지표 λ와 시간 단위 판단 구간 H로 중단 없이 실행할 확률 exp(−λH)를 구한다. forecastSeconds를 시간 단위로 변환하여 처리율 대리지표를 alpha와 비교하고 이후 유효한 그룹 손실 관측도 평가한다. 그룹 위험에 Rank 수를 다시 곱하거나 Trace 탐침 크기로 나누지 않는다. 자료 누락은 λ=0이 아니다. 매분 조회한다고 매분 새 시간당 예측이 생성되는 것도 아니다.

Source: [Risk schema](https://github.com/GProjectdev/HybridSpotVM_ManagementSystem/blob/5489397fbfb642fe5f4cf82a7902adc2f8698e36/config/crd/spotriskprofiles.yaml) · [collector status/data contracts](https://github.com/GProjectdev/HybridSpotVM_ManagementSystem/blob/5489397fbfb642fe5f4cf82a7902adc2f8698e36/internal/collector/inputs.go) · [default policy](https://github.com/GProjectdev/HybridSpotVM_ManagementSystem/blob/5489397fbfb642fe5f4cf82a7902adc2f8698e36/internal/policy/desai_group.go)

<a id="runtime"></a>

## 8. TrainingRuntime — 학습 실행을 어떻게 확인하는가?

Run은 Karmada에 `<run-name>-runtime`을 만들고 선택한 Member로 전파한다. spec에는 workloadRef(apps/v1 StatefulSet 이름·UID), sourceCluster, expectedWorldSize, port(기본 8298), container가 있다. Member 컨트롤러가 관측 결과를 쓰고 Resource Interpreter가 Karmada로 반영·집계한다.

구체적인 관측 경로는 다음과 같다.

1. 실제 Member StatefulSet과 현재 소유 Pod를 찾는다.
2. 예상 Rank마다 `http://<PodIP>:<port>/runtime`을 조회한다.
3. HTTP·JSON 유효성, Rank·World, 관측 시각, Worker Session과 현재 Pod·Node 식별 정보를 검사한다.
4. 전체 그룹이 일관되게 확보된 경우 집계한다. 이전 관측도 식별 정보가 일치할 때만 연결한다.
5. Run은 ResourceBinding 선택, Member Workload·Pod, Runtime Template 출처와 최신 전체 Rank 진전을 확인한 뒤 Running을 인정한다.
6. Coordinator도 Schedule 활성화 전에 실행·소유권·저장소 조건을 다시 확인한다.

| status 필드 | 의미 |
|---|---|
| phase / readyRanks / worldSize / observedAt | 수집 상태, 확보한 Rank 범위와 관측 시각. |
| workloadUID / memberWorkloadUID / observedTemplateUID | Karmada 원본·실제 Member Workload·전파된 Runtime Template 식별 정보. |
| globalStep / checkpointID / workerSession | 현재 공통 진전·Checkpoint Round 식별 정보·실행 Session. |
| pods[] | Pod별 UID·Node·Rank·globalStep·previousGlobalStep·관측 시각·실행 상태·시간. |
| iterationMeasurement | optimizer-update-window-v1을 max-rank-mean으로 집계한 최신 측정과 표본·Step·Session 근거. |
| checkpointProgress.commonStep / checkpointID / pods | 일치하는 Rank 저장 증거의 공통 저장 Step. 이것만으로 Durable 반출이 증명되지는 않는다. |
| completedRanks / pods[].completion | 명시적인 학습 프로세스 정상 종료 증거. GPU가 쉬는 것으로 추정하지 않는다. |
| clusters[] | Karmada 객체에 반영된 Member 관측 집계. |

<a id="economics"></a>

### 8.1 저장 Step과 복구시간은 어디서 얻는가?

저장 Step은 FluidCR의 Rank별 Immutable Round 저장 증거에서 시작하여 TrainingRuntime.status.checkpointProgress.commonStep으로 집계된다. Run은 여기에 일치하는 소유 Durable FluidCRMigration Archive와 전체 Rank 반출 증거를 추가로 요구한다. 최근 Runtime Step이나 latest라는 파일 이름만으로 결정하지 않는다.

복구시간은 검증된 복원과 현재 전체 Rank 진전을 확인한 뒤 TrainingRun.status.policyRecovery에 보존한다. 전환 요청부터 진전 확인까지의 경과시간 대리지표로 조율·준비도 포함하며 순수 Restore API 시간은 아니다. 재수행 시간은 (현재 공통 Step − 저장 공통 Step) × 유효한 반복 수행시간으로 구한다. 저장·실행·복구 증거가 일치하고 최신이어야 하며, 없으면 비용 조건을 사용할 수 없는 상태로 두고 초기 위험·가격 조건으로 판단한다.

Source: [Runtime schema](https://github.com/GProjectdev/HybridSpotVM_ManagementSystem/blob/5489397fbfb642fe5f4cf82a7902adc2f8698e36/config/crd/trainingruntimes.yaml) · [member HTTP collection](https://github.com/GProjectdev/HybridSpotVM_ManagementSystem/blob/5489397fbfb642fe5f4cf82a7902adc2f8698e36/internal/member/runtime.go) · [saved-step receipts](https://github.com/GProjectdev/HybridSpotVM_ManagementSystem/blob/5489397fbfb642fe5f4cf82a7902adc2f8698e36/internal/member/checkpoint_progress.go) · [Run observation gates](https://github.com/GProjectdev/HybridSpotVM_ManagementSystem/blob/5489397fbfb642fe5f4cf82a7902adc2f8698e36/internal/framework/observation.go) · [cost evidence](https://github.com/GProjectdev/HybridSpotVM_ManagementSystem/blob/5489397fbfb642fe5f4cf82a7902adc2f8698e36/internal/framework/group_economics.go)

<a id="backend"></a>

## 9. Checkpoint/Restore·자원 생성 리소스

<a id="fluidcr"></a>

### 9.1 FluidCRMigration: 같은 Kind의 세 가지 역할

Kind 이름만으로 역할을 판단하지 않는다.

- **주기 Schedule:** Coordinator가 Karmada에 `<run>-periodic`을 생성한다. spec.schedule.enabled·intervalSeconds, workloadRef, container, ctrlPort, resume 조건을 지정하고 현재 Member로 전파한다.
- **개별 실행 Round:** Member 엔진은 주기 저장의 하위 요청을 생성한다. Transition도 소유한 일회 저장 요청을 만들 수 있다. 엔진은 애플리케이션 일관 저장, Kubelet·Container Checkpoint와 Durable 반출을 수행한다.
- **Archive 증거:** Coordinator는 유효한 Member 하위 결과를 Karmada의 소유 Archive 객체(`archive-<childUID>`)로 보존한다. 이는 증거이며 전파하거나 새 저장을 실행하는 요청이 아니다.

observedGeneration, phase, currentRun·lastSuccessfulCheckpoint 참조, Rank별 status.pods[].checkpointID·podUID·rank·checkpointFiles[]를 확인한다. Archive File에는 sha256·durableRef·exportedAt이 있다. Schedule 생성, 애플리케이션 저장 응답, Container Archive 생성과 Durable 반출은 서로 다른 단계이다. 저장 실행 컨트롤러의 제어 주체는 하나로 정하고 기본 FluidCR Operator와 확장 엔진이 같은 요청을 독립적으로 처리하게 하지 않는다.

<a id="restore"></a>

### 9.2 RestoreRequest와 RestorePlan

| 리소스 / 필드 | 생성 주체와 의미 |
|---|---|
| RestoreRequest | Transition이 Karmada 요청을 생성·소유하고 복원 관리 컨트롤러가 처리한다. |
| spec.checkpointRef / workloadRef / trainingRuntimeRef | 정확한 Checkpoint 이름·UID·Generation·checkpointID와 Workload·Runtime 식별 정보. |
| spec.sourceCluster / targetCluster / pods[] | 출발지·목적지 Member, Archive Hash·Durable 위치를 포함한 전체 Rank 매핑. |
| spec.groupRestore | operationUID(Transition UID), sourceWorldUID, worldSize, sharedPVC, checkpointRoot와 현재 sourcePods. 과거 Archive Pod UID와 구분한다. |
| spec.sourceFenced / volumesReady | Backend 규약의 입력이다. 요청자가 임의로 설정하는 안전 증명이 아니다. 그룹 실행에서는 실행 차단·볼륨 증거를 별도로 얻는다. |
| RestorePlan | 복원 관리 컨트롤러가 요청 소유의 변경 불가 계획을 생성하고 출발지·목적지로 전파한다. 동일 Cluster이면 한 Member이다. |
| RestorePlan.spec.requestUID / groupRestore / pods | Member 실행을 정확한 요청·작업·Archive·Node 매핑에 연결한다. |
| Restore status: sourceFences / groupControl / verification | 출발지 삭제·실행 차단 증거, Prepare·Resume Job·NFS 식별 정보와 최종 Checkpoint·진전 검증. |

Backend는 출발지 실행을 차단하고 정확한 Archive·Node를 준비하여 Prepared 증거를 제공한다. Run은 이후 대상 배치·실행을 허용한다. 재개 후 Backend는 정확한 UID의 전체 Runtime과 재개 이후 관측한 두 번의 증가하는 표본을 확인한 뒤 Verified를 보고한다. Run도 기존 자원 반환 전에 진전을 확인한다. Cluster가 NotReady라는 이유만으로 접근 불가능한 출발지의 실행이 차단되었다고 판단하지 않는다.

<a id="provisioning"></a>

### 9.3 NodeProvision과 NodeProvisionNetConfig

NodeProvision은 VM 한 대의 실행 지시이며 학습 정책 리소스가 아니다. Capacity가 Karmada 원본과 대상 Member를 지정하면 해당 Member의 자원 생성 컨트롤러가 클라우드 API와 초기화·Join을 수행한다. 주요 spec은 netConfigName, provider, networkMode, hardwareType, region, instanceType, marketType, credentialsRef, awsConfig와 허용된 경우 fence이다. Capacity의 Market은 spot·on-demand, NodeProvision은 Spot·OnDemand이다.

`status.phase`, `instanceId`, `nodeName`, `memberUID`, `spot`, `fence`를 읽는다. spec.fence.operationUID·instanceID는 status.fence와 관측 Generation에 일치해야 한다. Spot Watcher는 자신의 NodeProvision·EC2 Instance를 확인한 뒤 status.spot의 atRisk·signalType·eventID·알림·중단 시각·Heartbeat를 갱신한다. Capacity가 이 정보를 Allocation 증거로 반영하고 Run이 읽는다.

NodeProvisionNetConfig는 운영자가 관리하는 Member 설정이며 spec.netConfigName으로 명시적으로 선택한다. 주요 항목은 clusterName, VPNRange, VPNServerPublicConfig, softwareConfig(Kubernetes·Runtime·GPU·NFS 준비)이다. 인증 참조와 서버 설정을 대상 Cluster에 맞춰야 한다. AWS VM도 onpre1에 Join하면 onpre1 Node이므로 Provider 위치로 소속 Cluster를 추정하지 않는다.

<a id="volumes"></a>

### 9.4 PVMetadata·PVMigration: 현재 경로와 구분

PVMetadata는 workloadRef·sourceCluster와 관측한 PV·PVC 식별 정보를 담으며 workloadUID·collectedAt·volumes·Member 관측을 제공한다. PVMigration은 metadataRef, sourceCluster, targetCluster, 필요한 ResourceBinding·sourceFenced와 sourcePVC→targetPVC를 참조한다. 상태에는 observedGeneration·phase·planHash·Work·Binding 증거가 있다. 보존되는 공유 NFS의 정보·바인딩을 조율하며 임의 Cloud Disk 데이터 복사나 학습 복원을 수행하지 않는다.

**현재 TrainingTransition은 매번 PVMigration을 생성하지 않는다.** sharedVolume 검사는 양쪽 PVC가 이미 Bound이고 PV·PVC UID 참조가 상호 일치하며 쓰기 가능한 동일 NFS Server·Path인지 요구한다. 조건이 안 맞으면 준비를 보류한다. 별도의 PV 조율 경로는 연계 시스템과 이전 배치 컨트롤러 코드에 있다. 따라서 Transition→PVMigration 생성 화살표를 무조건 그리거나 PVC 이름이 같으면 같은 저장소라고 가정해서는 안 된다.

<a id="walkthroughs"></a>

## 10. 객체를 따라 이해하는 동작 예시

<a id="initial"></a>

### 10.1 온프레미스에서 A 실행 후 GPU가 부족할 때 B 제출

1. 사용자는 A의 StatefulSet·Service·저장소와 Execute TrainingRun을 준비한다. Run이 Karmada 배치 조건과 Runtime 등록을 구성한다.
2. Karmada가 A를 전파한다. Pod Gate는 정확한 실행 허가를 기다리며 Runtime 경로가 전체 Rank를 확인한다. Coordinator는 Running·식별·저장소 검사 후 주기 FluidCR Schedule을 활성화한다.
3. 이후 B를 별도 StatefulSet·Run으로 제출한다. Run이 확인된 부족 상태와 대기·준비 시점을 기록한다.
4. 준비가 필요하고 위험·가격·Template이 유효하면 Run이 TrainingCapacity를 만든다. Capacity는 NodeProvision을 전파하고 자원 생성 시스템이 GPU Worker를 준비한다.
5. Run이 초기 배치 허용 조건을 정하면 Karmada가 배치하고 정확한 대상 Pod가 실행 허가를 받는다. Cloud 실행 확정 전에 온프레미스 자원이 확보되면 B를 온프레미스에 두고 사용하지 않은 소유 Cloud 자원을 반환할 수 있다.

<a id="replacement"></a>

### 10.2 위험 갱신으로 시장 구성 변경이 필요한 경우

1. Collector가 SpotRiskProfile에 현재 위험과 별도의 가격 증거를 쓴다.
2. Run은 resourcePolicyObservation을 기록하고 Coordinator는 별도로 저장 주기를 재평가한다. 주기만 바뀐다고 VM 전환을 생성하지 않는다.
3. 실제 시장 구성이 달라져야 하면 Run은 새 자원을 Capacity에 추가하기 전에 변경 불가 TrainingTransition을 생성한다.
4. Capacity가 대상 VM을 준비한다. Transition은 이미지·GPU·NFS를 확인하고 계획된 새 저장과 RestoreRequest를 요청한다.
5. 복원 시스템이 실행 차단·대상 준비를 수행한다. Run은 Prepared 증거를 확인하여 배치와 대상 실행 허가를 변경한다.
6. Verified와 최신 전체 Rank 진전을 확인하면 Run이 기존 항목의 Retire를 요청한다. Capacity·Provider가 정리하고 Transition이 완료를 확인한다.

<a id="failure"></a>

### 10.3 실제 선점 또는 온프레미스 장애

Spot Watcher → Member NodeProvision.status.spot → Capacity Allocation 증거 → Run Trigger → TrainingTransition(mode=Preemption)으로 연결된다. Failover를 허용한 상태에서 온프레미스 장애가 확인되면 mode=Failover가 된다. 둘 다 제한된 저장·대체 Archive 선택과 앞서 설명한 복원·실행 차단 조건을 사용한다. 장애 신호만으로 대상 실행이나 임의 출발지 Node 삭제를 허용하지 않는다. 외부 온프레미스 자원이 자동으로 Provider 소유가 되지는 않는다.

<a id="inspection"></a>

## 11. 하나의 작업을 확인하는 방법

각 API에 맞는 kubeconfig를 사용한다. 다음은 조회 전용 명령이며 Namespace·Run 이름은 예시이다. Run에서 시작하여 참조하는 Capacity·Transition과 UID를 따라간 뒤 일치하는 Member 객체를 확인한다. Karmada 상태에서는 관계없는 이전 Member 항목이 아니라 선택한 Cluster 관측을 사용한다.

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

저장·복원마다 Run UID, Transition UID, Request·Plan UID, Template·Member Generation, 현재·과거 Pod 식별 정보, checkpointID, Archive Hash·durableRef와 재개 후 관측을 맞춘다. TrainingRun.status.checkpoint.phase=Scheduled, NodeProvision.status.phase=Ready, RestorePlan.status.phase=Prepared, RestoreRequest.status.phase=Verified는 각각 다른 사실이다. 다음 단계를 진행시키려고 상태를 수동 설정하지 않는다.

<a id="limits"></a>

## 12. 이전 API·Backend 커스터마이즈·적용 한계

저장소에는 이전 제어 경로의 **NodeRequest**, **SpotReplacement**, **SpotRecovery** CRD도 남아 있으며 **TrainingPolicy**는 과거 문서에 등장한다. 현재 TrainingRun 사용 시 추가로 생성해야 할 사용자 입력은 아니다. 같은 Workload에 이전·현재 요청을 중복 제출하거나 동일 작업을 소유하는 두 세대 컨트롤러를 함께 실행하지 않는다.

| 이전 Kind | 이전 경로에서의 역할 |
|---|---|
| NodeRequest | Workload·자원 정책 요구를 담던 이전 사용자 입력이다. config/crd/noderequests.yaml과 보관된 v6 문서를 참고한다. |
| SpotReplacement | 기존·대체 NodeProvision, 목표 시장과 Partial Checkpoint·Restore 매핑을 묶은 동일 Cluster의 변경 불가 교체 작업이다. |
| SpotRecovery | 이전 선점·정리 작업을 RestoreRequest·Checkpoint·기존 NodeProvision 식별 정보에 연결한다. |

TrainingRun 스키마는 worldSize를 최대 128로 허용하지만 확인한 복원 Backend는 전체 그룹을 최대 64로 검증한다. 따라서 CRD 접수가 모든 크기의 End-to-End 지원을 뜻하지 않는다. 자원 상한, 전체 그룹 식별, 쓰기 가능한 공유 NFS와 호환 GPU·Runtime 조건도 적용된다.

**현재 Checkpoint/Restore 경로는 FluidCR에 맞춰져 있으며 다른 Backend에는 커스터마이즈가 필요하다.** Runtime 정보, Rank별 일관 저장·공통 Step, 변경 불가·Durable 결과물, 복원·재개 실행과 전체 Rank 검증을 맞춰야 한다. 출발지 실행 차단·UID 소유권도 유지한다. 애플리케이션 모델 상태 재시작이 CRIU 프로세스 복원과 자동으로 같은 의미가 되지는 않는다. [커스터마이즈 안내](../usage/system-guide.ko.md#11-fluidcr-이외의-checkpointrestore-시스템을-사용할-경우)를 함께 읽는다.

<a id="sources"></a>

## 13. 소스에서 확인할 위치

위 프레임워크 소스 링크는 확인한 커밋으로 고정했다. 아래 외부 소스는 사용 안내에 기록한 의존 버전이다. My_FluidCR은 연결 도구에서 저장소를 읽을 수 없어 로컬 소스로 확인했으며 링크 접근에 별도 권한이 필요할 수 있다.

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
