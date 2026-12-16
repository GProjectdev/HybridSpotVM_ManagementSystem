[English](system-guide.md) | [한국어](system-guide.ko.md)

# 하이브리드 학습 프레임워크: 시스템 개요 및 연계 리포지토리 사용 안내

소스 확인일: 2026년 12월 16일. 영어본을 기본으로 하고 한국어 번역본을 별도로 제공한다. 확인한 TrainingRun 구현과 의존 시스템을 설명한다. 소스 브랜치는 2절에 표시하며, 기본 브랜치에 해당 구현 전체가 있다고 가정해서는 안 된다.

## 1. 이 시스템은 무엇인가?

이 프레임워크는 Karmada에 등록된 온프레미스와 퍼블릭클라우드 Kubernetes Member Cluster에서 분산 GPU 학습을 운영한다. 핵심 목적은 클라우드 GPU를 언제 사용해야 하는지 판단하고, 자원 사용을 Checkpoint 및 복구 작업과 함께 조율하는 것이다. 기존 배치 기능에 학습 상태를 고려한 자원 준비와 복구 제어를 추가한다.

- 온프레미스 우선: 사용할 수 있는 로컬 GPU가 있으면 먼저 사용한다. 자원이 부족하면 사용자 대기시간과 클라우드 준비시간을 고려하여 필요한 시점에 클라우드 자원을 준비한다.

- 위험을 고려한 클라우드 운영: 유효한 Spot 위험·가격 정보로 Spot 또는 On-Demand 구성을 선택하고, 필요한 측정값이 확보되면 Checkpoint 주기를 조정한다.

- 복구 조율: 대체 자원을 준비하고 복원 가능한 Checkpoint를 선택한 뒤, 기존 학습 그룹의 실행을 차단한다. 복원한 그룹의 학습 진전까지 확인하고 기존 자원을 반환한다.

클러스터 선택과 리소스 전파는 Karmada가 담당한다. 클라우드 자원 생성, Checkpoint/Restore 실행, 영속 볼륨 연계는 관련 리포지토리가 제공한다. 이 프레임워크는 해당 기능들을 연결하며 Kubernetes나 Karmada를 대체하지 않는다.

현재 Checkpoint/Restore 연계는 FluidCR과 이에 연결된 복구 컨트롤러에 맞춰져 있다. 다른 Checkpoint/Restore 시스템을 사용하려면 요청 방식, 저장 결과, 복원 절차, 검증 경로를 커스터마이즈해야 한다. 이미지나 리소스 이름만 변경해서 연결할 수 있는 구조는 아니다.

## 2. 관련 리포지토리와 확인해야 할 버전

일부 GitHub 기본 브랜치 README는 이전 NodeRequest 기반 시스템을 설명한다. 이번에 확인한 TrainingRun 기반 구현은 아래 브랜치에 있다. 각 리포지토리는 해당 브랜치 또는 고정 커밋을 기준으로 읽어야 한다. 리포지토리 이름이나 동일한 v7.0 태그만으로 구성요소 사이의 호환성이 보장되지는 않는다.

### HybridSpotVM_ManagementSystem

https://github.com/GProjectdev/HybridSpotVM_ManagementSystem

확인 브랜치: feat/onprem-first-training-controllers-20261126
확인 커밋: 95123f06c4647d489671978121416d006a99d306

https://github.com/GProjectdev/HybridSpotVM_ManagementSystem/tree/95123f06c4647d489671978121416d006a99d306

### PublicCloud-VM-Provisioner_test

https://github.com/GProjectdev/PublicCloud-VM-Provisioner_test

확인 브랜치: fix/explicit-netconfig-selection-20261126
확인 커밋: 4e788ee434e58b70b4438f77d1d4d2ef625a7fc1

https://github.com/GProjectdev/PublicCloud-VM-Provisioner_test/tree/4e788ee434e58b70b4438f77d1d4d2ef625a7fc1

### My_FluidCR

https://github.com/GProjectdev/My_FluidCR

확인 브랜치: feat/framework-completion-20261126
확인 커밋: f8f74b3506435ef860372574ef89c750d785c3e3

https://github.com/GProjectdev/My_FluidCR/tree/f8f74b3506435ef860372574ef89c750d785c3e3

### Stateful-Migration-Operator-with-PV

https://github.com/GProjectdev/Stateful-Migration-Operator-with-PV

확인 브랜치: fix/durable-checkpoint-staging-20261126
확인 커밋: c894c327d69b308fac9ef3d567de8f22ca23c544

https://github.com/GProjectdev/Stateful-Migration-Operator-with-PV/tree/c894c327d69b308fac9ef3d567de8f22ca23c544

### Karmada_with_PVMigration

https://github.com/GProjectdev/Karmada_with_PVMigration

확인 브랜치: main
확인 커밋: b1f5ffe03d4761cab4c8cbaab0a55f85abe1e629

https://github.com/GProjectdev/Karmada_with_PVMigration/tree/b1f5ffe03d4761cab4c8cbaab0a55f85abe1e629

프레임워크, 자원 생성, 복원, PV 시스템은 GitHub 문서도 확인했다. My_FluidCR은 연결된 GitHub 도구에서 404가 반환되어 위에 표시한 로컬 체크아웃을 기준으로 설명했다. 이것만으로 해당 저장소의 비공개 여부, 삭제 여부 또는 연결 도구의 접근 제한 여부를 확정할 수는 없다.

예를 들어 프레임워크의 확인 브랜치를 내려받아 커밋을 고정하려면 다음과 같이 한다. 다른 리포지토리는 위에 표시한 각각의 브랜치와 커밋을 사용한다. 수정 중인 체크아웃을 덮어쓰지 않고 새 디렉터리에 Clone한다.

```bash
git clone --branch feat/onprem-first-training-controllers-20261126 https://github.com/GProjectdev/HybridSpotVM_ManagementSystem.git hybrid-training-reviewed
git -C hybrid-training-reviewed checkout --detach 95123f06c4647d489671978121416d006a99d306
```

## 3. 각 구성요소는 무엇을 담당하는가?

### Management Cluster와 Karmada API

관리 컨트롤러는 Management Kubernetes Cluster의 Pod로 실행되면서 Karmada API Server의 객체를 제어할 수 있다. 컨트롤러가 실행되는 클러스터와 제어 대상으로 사용하는 API는 구분해야 한다. Member 컨트롤러는 Member 내부 객체를 처리하고 관리 영역에서 사용할 증거를 보고한다.

- TrainingRun Controller: 학습 요청, 배치·실행 상태, 위험·가격 정보를 읽는다. 대기, 클라우드 GPU 준비, 자원 구성 변경을 판단하고 하위 요청을 생성·조율한다.

- TrainingCapacity Controller: 자원 생성·관리 시스템을 통해 요청된 VM 구성을 구현한다. 준비·유지·실행 차단·반환을 관리하며 학습 정책 결정이나 Restore 자체를 수행하지 않는다.

- TrainingTransition Controller: 교체·복구의 순서를 관리한다. 대상 준비, Checkpoint 선택·요청, 복원 시스템으로의 전달과 완료 조건을 처리한다. 클라우드 API를 직접 구현하는 구성요소는 아니다.

- Checkpoint Coordinator: 사용자 설정, 실행 상태, 유효한 위험 정보와 저장 비용으로 Checkpoint 요청 시점을 결정한다. 프레임워크 실행 파일 이름은 training-run-checkpoint-coordinator이다.

- Spot Risk Collector: 위험·예측 자료를 확인하고 필요한 가용성 자료를 설정된 수집 서비스에 요청한다. 활성화된 경우 AWS 가격도 주기적으로 조회한다. SpotRiskProfile 상태에 위험과 가격의 갱신 정보를 구분하여 제공한다. 실행 파일 이름은 public-cloud-vm-collector이다.

- Karmada: 순서가 있는 ClusterAffinities와 전파 규칙으로 Member Cluster를 선택하고 리소스를 전파한다. 프레임워크는 배치 조건과 복구 진행 조건을 제공한다.

### Member Cluster

- TrainingRuntime Controller: Pod 내부 Runtime API를 조회하여 Rank 식별 정보, 학습 진전, Checkpoint 식별 정보와 시간을 기록한다. Pod가 Ready라는 사실만으로 전체 DDP Rank가 학습 중이라고 판단하지 않는다.

- 자원 생성·관리 시스템: GPU VM을 생성·Join하고 준비 상태나 선점·실행 차단 정보를 보고한다. 주로 Public Cloud Member에서 사용하며, 별도 대상 설정으로 다른 Member에 Join하는 검증용 Worker를 구성할 수도 있다.

- Checkpoint/Restore 및 볼륨 시스템: 저장, 내구성 있는 결과물 반출, 스토리지·복원 대상 준비, 복원을 실행하고 확인된 결과를 보고한다.

- Spot Watcher: Spot Node에서 IMDSv2의 AWS 선점 알림을 관측하여 자원 생성·제어 경로에 보고한다. 별도의 Execution Gate 보조 프로그램은 현재 Pod UID에 연결된 실행 허가가 없으면 학습을 시작하지 못하도록 한다.

Capacity와 Transition을 분리한 이유는 “이 VM들을 확보한다”와 “이 학습 그룹을 안전하게 옮긴다”의 완료 조건이 다르기 때문이다. Capacity는 기존 학습이 계속되는 동안 새 VM을 준비할 수 있다. Transition은 Checkpoint·기존 실행 차단·복원 증거를 확인한 뒤 반환을 진행하도록 조율한다. 따라서 새 자원이 생겼다고 기존 VM을 즉시 삭제하지 않는다.

## 4. 리포지토리별 사용 방법

### 4.1 HybridSpotVM_ManagementSystem — 전체 운영 조율

확인 브랜치의 docs/releases/v7.0-policy-release.txt와 docs/releases/workflow-update-20261204.txt부터 읽는다. TrainingRun·TrainingCapacity·TrainingTransition 스키마는 config/framework/, TrainingRuntime·SpotRiskProfile 스키마는 config/crd/에 있다. 핵심 구현은 internal/framework/, internal/member/, internal/policy/에 있다.

scripts/build-v7.sh는 현재 구성요소 8개를 각각의 컨테이너 이미지로 빌드한다. 커밋된 소스만 사용하므로 릴리스 빌드 전 검토한 코드를 커밋해야 한다. 구성요소 이름이 없는 v7.0 별칭은 TrainingRun Controller를 가리키며, 모든 컨트롤러가 한 컨테이너에 들어 있다는 뜻이 아니다. 나머지는 구성요소별 태그를 사용하므로 배포 명세에서 올바른 이미지를 지정해야 한다.

```bash
# Run from the reviewed framework checkout; build only.
export IMAGE_REPOSITORY=registry.example.org/team/hybrid-training
export IMAGE_TAG=v7.0
export RELEASE_OUTPUT=/tmp/hybrid-training-release
PUSH_IMAGES=0 bash scripts/build-v7.sh
```

PUSH_IMAGES=1로 설정하면 지정 레지스트리로 이미지를 게시한다. 재현 가능한 배포를 위해 커밋과 이미지 Digest를 함께 기록한다. 이전 scripts/install-system.py와 관리 영역 배포 명세만으로 현재 TrainingRun 프레임워크 전체가 설치되는 것은 아니다. 현재 컨트롤러 Deployment, RBAC, 인증 설정, CRD를 함께 맞춘 배포 구성을 사용해야 한다.

### 4.2 PublicCloud-VM-Provisioner_test — 자원 생성·관리

이 리포지토리는 NodeProvision 요청을 받아 VM 생성, 초기화·네트워크 설정, Kubernetes Node Join과 GPU 준비 확인을 수행한다. NodeProvisionNetConfig는 네트워크·초기화 설정을 지정한다. 이 이름들은 구현상의 리소스 이름이며 일반적인 역할은 자원 생성·관리이다. 프레임워크가 관리하는 작업의 VM 요청은 보통 TrainingCapacity가 생성한다.

docs/pre-deployment-preparation-guide.md, docs/aws-seoul-g5-spot-guide.md, docs/aws-seoul-g5-ondemand-guide.md, docs/node-software-guide.md와 WireGuard 설정 안내를 읽는다. 생성 기능을 켜기 전에 AWS 인증, AMI, Subnet, 보안 그룹, 정확한 AZ·유형, Kubernetes Join 접근 및 명시적인 네트워크 설정을 준비한다. 일부 예제는 g5.xlarge를 사용하므로 g5.2xlarge를 쓸 때에는 의도적으로 변경해야 한다.

Makefile에는 CRD 설치와 컨트롤러 배포 대상이 있으며 빌드·Push에는 CONTAINER_TOOL=buildah를 사용할 수 있다. 설치·배포 전에 대상 Member의 kubeconfig를 지정한다. 소유 NodeProvision을 삭제하면 Finalizer 경로로 VM 정리가 진행되므로 정리 실패를 우회하려고 Finalizer를 제거해서는 안 된다. 이 시스템이 독자적으로 학습 정책을 정하거나 Spot 실패를 임의로 On-Demand 요청으로 바꾸지는 않는다.

### 4.3 My_FluidCR — 학습 측 Checkpoint/Restore 지원

FluidCR은 현재 연계에 사용하는 학습 Launcher·Runtime Hook, Pod 내부 제어 API, Admission 주입과 분산 Checkpoint·재개 지원을 제공한다. 확인한 체크아웃의 README.md, docs/ddp-kubernetes-experiment-guide.md, docs/training-runtime-contract.md, docs/full-group-prepare.md, docs/group-control-cli.md를 읽는다.

서로 맞는 Payload·Webhook·Group-Control 이미지와 호환 Node Runtime을 준비한다. pip 패키지만 설치해도 Kubernetes Operator가 설치되거나 GPU 프로세스 상태를 복원할 수 있게 되는 것은 아니다. 문서화된 경로에는 호환 CRIU·CRI-O 지원이 필요하며, 출발지와 목적지의 GPU Driver·CUDA·NCCL·Runtime 호환성을 확인해야 한다.

Pod를 만들기 전에 대상 Namespace의 주입 기능과 Workload의 명시적 사용 설정을 적용한다. 현재 Annotation에는 fluidcr.dcnlab.com/inject, fluidcr.dcnlab.com/container, fluidcr.dcnlab.com/checkpoint-claim이 있다. Rank·World 정보, 공유 Checkpoint Mount와 Pod별로 구분되는 Checkpoint 경로를 설정한다. 기존 Pod에 Admission 시점의 주입을 반영하려면 Pod를 다시 생성해야 한다. 학습 진입점에는 보통 fluidcr-launcher python -u train.py를 사용한다.

### 4.4 Stateful-Migration-Operator-with-PV — 저장·복원 실행

프레임워크가 사용하는 멀티클러스터 복원 실행 시스템이다. Checkpoint 실행·결과물 처리와 RestoreRequest·RestorePlan 절차를 관리하며 기존 실행 차단, 대상 준비, Admission, 재개를 처리한다. docs/group-restore-execution.md를 먼저 읽고 docs/e2-checkpoint-publication.md, docs/runtime-installation.md, docs/crio-cdi-restore.md를 확인한다.

Karmada와 Member에 필요한 CRD, 관리·Member 컨트롤러, Resource Interpreter, Webhook, 결과물 처리 구성요소와 신뢰할 수 있는 Group-Control 이미지를 설치한다. RestoreRequest는 Karmada 측 요청이고 RestorePlan은 출발지와 목적지로 전파된다. 동일 클러스터 교체라면 한 Member가 대상이다. 이전 수동 Archive 예제를 자동 End-to-End 사용법으로 간주하지 말고 현재 전체 그룹 복원 규약을 따른다.

FluidCRMigration을 처리하는 활성 Checkpoint 컨트롤러는 하나로 정한다. 기본 FluidCR Operator와 확장 Checkpoint 컨트롤러가 같은 요청을 독립적으로 동시에 처리하게 해서는 안 된다. FluidCR Payload·주입 기능은 사용하되 Checkpoint 실행의 제어 주체를 명시적으로 정한다.

### 4.5 Karmada_with_PVMigration — 공유 볼륨 연계

리포지토리 이름과 달리 현재 구현은 별도의 영속 볼륨 이전·연계 시스템이며, 기존 Karmada 자체를 교체해야 한다는 뜻이 아니다. PVMetadata와 PVMigration으로 출발지 볼륨 정보를 확인하고 목적지 PV·PVC 바인딩 증거를 관리한다. docs/deployment.md와 docs/hybridspotvm-integration.md를 읽는다.

관리·Member 구성요소, CRD, Karmada RBAC와 Resource Interpreter 설정을 배포한다. 현재 통합 경로는 보존되는 공유 NFS를 사용하므로 출발지와 목적지가 동일한 NFS Server·Export Path를 가리켜야 한다. 임의의 스토리지 데이터를 클라우드 사이에서 복사해주는 기능은 아니다. PVMigration의 Completed는 스토리지 관련 증거이며 학습 복원·재개의 증거가 아니다.

## 5. 환경 준비와 설치 순서

먼저 Management Kubernetes Cluster, 기존 Karmada, 등록된 온프레미스·클라우드 Member, 네트워크 접근, 쓰기 가능한 공유 저장소와 호환 GPU Runtime을 준비한다. 선택한 토폴로지에 필요하면 WireGuard를 사용한다. AWS에 있는 VM도 온프레미스 Member에 Join했다면 해당 Member의 Node이다. 실제 Join한 Member의 Kubernetes API로 조회해야 한다.

- 순서 1 — 기반 환경: Member 등록, DNS·Rendezvous 통신, NFS, GPU Driver·Device Plugin과 복원 가능한 Runtime을 준비한다.

- 순서 2 — 실행 의존 기능: 검토한 인증·네트워크 설정의 자원 생성 시스템, 볼륨 연계, FluidCR Payload·주입, 제어 주체를 명확히 한 저장·복원 컨트롤러를 구성한다.

- 순서 3 — 프레임워크: 현재 CRD와 컨트롤러를 설치하고 Karmada·Member 접근을 구분한다. 유료 학습 실행을 허용하기 전에 위험 자료, 가격, Runtime 접근과 Execution Gate를 설정한다.

Management, Karmada, 온프레미스 Member, 클라우드 Member의 kubeconfig를 구분한다. 아래 경로는 예시이며 인증정보를 리포지토리에 복사하지 않는다. Member kubeconfig 파일 이름은 Karmada의 정확한 Cluster 이름과 일치시킨다.

```bash
export MGMT_KUBECONFIG=/secure/management.kubeconfig
export KARMADA_KUBECONFIG=/secure/karmada.kubeconfig
export ONPRE1_KUBECONFIG=/secure/members/onpre1.kubeconfig
export AWS_KUBECONFIG=/secure/members/aws1.kubeconfig

kubectl --kubeconfig="$KARMADA_KUBECONFIG" get clusters
kubectl --kubeconfig="$ONPRE1_KUBECONFIG" get nodes
kubectl --kubeconfig="$AWS_KUBECONFIG" get nodes
```

관리 영역 프레임워크 배포에는 KUBECONFIG로 Karmada 인증을, TRAINING_NAMESPACE로 학습 Namespace를, POD_NAMESPACE로 Leader Election을 사용하는 컨트롤러 실행 Namespace를 지정한다. Member 관측이 필요한 컨트롤러에는 <cluster-name>.kubeconfig 파일이 있는 절대 경로를 TRAINING_MEMBER_KUBECONFIG_DIR로 지정한다. Run Controller의 Execution Gate에는 TRAINING_GATE_IMAGE와 TRAINING_GATE_CREDENTIAL_SECRET을 설정한다. 범위를 제한한 인증을 Mount하고 필요한 API 권한을 부여한다. Management에서 실행되는 Pod에 Karmada·Member 권한이 자동으로 주어지는 것은 아니다.

## 6. 사용자가 제출하는 리소스

운영자는 클러스터 기반 환경과 자원 생성 Template을 준비한다. 학습 사용자는 Workload와 운영 요구사항을 제출한다. 일반적으로 사용자가 컨트롤러 소유의 TrainingCapacity·TrainingTransition이나 TrainingRuntime 상태를 직접 만들고 수정하지 않는다.

- Namespace, 학습 이미지, 데이터·모델 접근, 공유 Checkpoint PVC, GPU 요구량, Headless Service와 DDP Rendezvous 설정을 준비한다. 배치 후보 Member에서 실제로 사용할 수 있어야 한다.

- 클라우드를 사용하려면 검토한 Immutable 자원 생성 Template ConfigMap(nodeProvisionSpec.json)과 대상 Region·AZ·Instance Type에 맞는 SpotRiskProfile을 선택한다. Template은 배포 환경별 설정이며 클라우드 Access Key를 넣는 곳이 아니다.

- Karmada API의 동일 Namespace에 StatefulSet과 TrainingRun을 생성한다. 전파 전에 FluidCR 사용 설정과 Execution Gate 조건을 준비한다. 프레임워크가 배치 제어를 확보하기 전에 Workload를 전파하는 광범위한 PropagationPolicy가 충돌하지 않도록 한다.

TrainingRun의 주요 입력은 workloadRef, onPremiseCluster, worldSize, 대기·준비시간, checkpointSeconds, checkpointMode, resourcePolicy, 클라우드 허용·대상·Template·Profile·자원 상한·종료시각 및 별도의 Failover 허용이다. World Size는 DDP Workload와 맞아야 한다. cloud.maxWorkers는 교체 중 중복 자원도 포함하는 상한이며 활성 Rank 수가 아니다.

다음은 관측 전용 요청 형식 예시이며 전체 설치 명세나 실행 가능한 학습 Workload가 아니다. 지정한 StatefulSet은 별도로 있어야 한다. Observe는 자원 생성이나 배치 변경을 허용하지 않으며 이 예제 생성만으로 실제 실행을 검증할 수는 없다.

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

승인된 클라우드 실행에는 처음부터 mode=Execute와 executionGate=true로 설정한 새 Run을 검토하여 생성하고 cloud.allowed, cluster, templateRef, riskProfileRef, maxWorkers와 RFC3339 절대 종료시각을 지정한다. mode와 executionGate는 변경 불가이므로 기존 Observe 예제를 Patch하여 Execute로 바꾸지 않는다. 4-Rank 전체 교체에는 기존 4대와 준비 4대를 합쳐 일시적으로 8대가 필요할 수 있다. 계정 Quota에는 다른 사용량도 포함해야 한다. Failover가 필요하면 별도로 활성화한다. 실제 Workload·컨트롤러 배포와 함께 검토하며, 필드의 담당 주체와 변경 불가 조건은 [컴포넌트·CRD 설명](../reference/components-and-crds.ko.md#trainingrun)을 참고한다.

TrainingRun의 운영 요구사항과 Karmada PropagationPolicy를 혼동하지 않는다. TrainingRun은 학습 실행 의도와 수명주기 조건을, Karmada 정책은 배치와 전파를 표현한다. 프레임워크가 둘을 연결한다.

## 7. 주요 동작 흐름

### 7.1 온프레미스 배치와 자원 부족 시 클라우드 사용

작업 A는 생성된 배치 조건에 따라 Karmada가 온프레미스 Member에 배치한다. TrainingRuntime은 전체 Rank의 최신 실행 상태를 수집한다. 주기적 Checkpoint는 StatefulSet 생성이나 Ready Replica 수만 보고 시작하지 않고 유효한 학습 실행·진전 증거를 사용한다.

A 이후 제출한 작업 B에 필요한 온프레미스 GPU가 부족하면 Run Controller가 부족 상태를 관측하고 허용 대기시간에 맞춰 준비 시점을 정한다. Capacity는 요청한 클라우드 Worker를 준비한다. 대기 조건과 실제 자원 준비가 충족되면 클라우드 배치를 허용한다. 클라우드 실행이 확정되기 전에 온프레미스 자원을 사용할 수 있게 되면 온프레미스에 배치하고 사용하지 않는 소유 클라우드 자원을 취소·반환할 수 있다.

### 7.2 위험 지표 갱신과 계획된 교체

Collector가 Profile의 증거를 갱신하면 Run은 자원 선택을, Coordinator는 저장 주기를 재평가한다. 교체가 필요하면 Run·Transition·Capacity가 대상 자원과 복원 요청을 조율한다. 기존 그룹 반환 전에 새 자원을 준비한다. 복원 시스템은 출발지 실행 차단과 대상 준비를 확인하며 Karmada는 허용된 배치 조건에 따라 전파한다. 요구된 대상 검증이 완료된 뒤 기존 자원을 반환한다.

### 7.3 실제 선점 또는 온프레미스 장애

Spot 선점 알림이나 확인된 Workload 장애는 복구 경로로 연결된다. 사전 알림이 있으면 제한된 시간 안에 긴급 저장을 시도할 수 있으나 이미 Node를 잃었다면 마지막으로 내구성이 확인된 Checkpoint를 사용해야 한다. 대상 준비가 출발지 실행 차단을 대신하지 않는다. 접근 불가능한 온프레미스의 실행을 사용 가능한 수단으로 안전하게 차단할 수 없다면 기존 프로세스가 사라졌다고 가정하지 않고 복구를 보류해야 한다.

복원 후에는 예상 Checkpoint와 정확한 Pod 식별 정보로 전체 대상 그룹을 확인한다. 전체 그룹 복원 규약에서는 재개 이후 관측한 두 번의 증가하는 Runtime 표본을 확인한 뒤 RestoreRequest가 Verified가 된다. Pod Running, RestorePlan Prepared, PVMigration Completed는 각각 다른 중간 상태를 뜻한다.

## 8. 위험·가격·Checkpoint 정책

현재 기본 방식은 desai-group-v2이다. 입력 위험 지표를 시간당 그룹 수준 위험률로 해석하여 설정된 판단 구간에 포아송 모형을 적용한다. 중단 없이 실행할 확률을 처리율 대리지표로 사용하고 alpha와 비교한다. 이는 위험 기반 근사이며 전체 학습 처리율의 직접 측정값은 아니다. 기본 판단 구간은 1시간, alpha는 0.8이다.

복구 비용 증거가 없는 초기에는 유효한 가격과 위험·처리율 조건으로 판단한다. 이후 현재 유효한 Durable Checkpoint, 반복 수행시간과 검증된 복구 관측이 확보되면 예상 손실과 On-Demand 유지 비용 조건도 평가한다. 복구시간이 없다고 0으로 대체하지 않는다. 현재 기본 정책은 그룹 전체 Spot 또는 전체 On-Demand를 선택하며 이전 혼합 방식은 명시적 호환 옵션이다. 기본 정책을 자동 혼합 Spot·OD 최적화나 GPU 대수 자동 확장으로 설명해서는 안 된다.

이 그룹 위험 경로에서는 Rank 수를 다시 곱하거나 Trace 탐침 요청 크기로 나누지 않는다. 따라서 Profile은 의도한 그룹 대리지표의 의미를 가져야 한다. Checkpoint 주기 조정은 측정한 동기식 저장·반출 비용과 예상 재수행 부담을 사용자 주기·운영 상한 안에서 비교한다. 연구의 취지를 현재 동기식 Backend에 맞게 적용한 것이며 논문의 비동기 GPU-to-DRAM 구현 자체는 아니다.

온프레미스, 전체 On-Demand, Fixed 저장 모드는 시스템 상한 안에서 사용자 주기를 사용한다. Spot Adaptive 모드도 유효한 저장·복사 측정 전에는 사용자 주기로 시작하며 위험 정보가 없거나 무효하면 제한된 보수적 주기를 사용한다. Profile 조회, 가격 조회와 위험 예측의 주기는 구분한다. 일반적인 Profile 조회는 60초, AWS 가격 조회는 900초이며 시간 단위 예측은 Estimator의 시간 단위 갱신에 따라 바뀐다. 매분 조회한다고 매분 새로운 시간당 위험값이 생성되는 것은 아니다.

## 9. 가용성 수집과 외부 자료 요청

가용성 수집 서비스는 별도 여섯 번째 리포지토리가 아니라 프레임워크의 tools/availability/에 있다. tools/availability/README.txt와 config/samples/11-spot-risk-profile-collected.yaml을 읽는다. Collector는 설정된 HTTPS 서비스에 중복 실행을 방지하는 자료 요청을 보낼 수 있으며 서비스·Worker·Watchdog는 제한된 수집 작업을 별도로 관리한다.

수집 Endpoint, datasetKey, 인증 Secret 참조, 자료 기간·유효성 조건과 Estimator Feed를 설정한다. 자료와 Estimator 증거의 검사를 통과해야 위험 Profile을 사용할 수 있다. 예제는 4주 이력을 요구하므로 서비스를 활성화하거나 짧은 탐침 몇 번을 수집한 것만으로 조건이 충족되지는 않는다.

자료 요청 자체는 유료 GPU 생성 허가가 아니다. 허용 Pool, Quota, 예산, 종료시각과 탐침 상한은 서버 측 운영 조건으로 관리한다. 현재 Backend에는 서울 g5.2xlarge 탐침이 포함되어 있으므로 프레임워크의 일반적 역할만 보고 Backend까지 설정·개발 없이 다른 환경에서 동작한다고 판단해서는 안 된다.

원본 응답을 보존하고 Quota, 권한, 설정, Timeout, 실제 용량 부족을 구분한다. VM 3대 확보 성공은 최소 확보 수량의 관측이며 AWS에 정확히 3대만 있었다는 증거가 아니다. 결측·검열 표본을 가용성 0이나 만들어낸 선점 사건으로 바꾸지 않는다. 가격은 이 가용성 자료와 별개로 설정한 클라우드 API 경로에서 얻는다.

## 10. 동작 확인과 중지·정리

다음 명령은 객체 조회용이다. 실제 Namespace와 Workload 이름으로 바꾼다. Karmada의 요청·배치부터 확인한 뒤 Member의 VM·Pod·Runtime 증거를 확인한다. 컨트롤러 Deployment가 Available이라는 것은 프로세스 실행의 증거이며 GPU 복구 성공의 증거는 아니다.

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

개별 작업은 TrainingRun, TrainingTransition, FluidCRMigration, RestoreRequest, RestorePlan을 -o yaml로 확인한다. Run·Operation UID, 관측 Generation, 출발지·목적지 Pod UID, Checkpoint ID, Archive Hash·Durable 참조, 실행 차단 증거와 최신 Rank 진전을 맞춰 본다. 익숙한 이름의 이전 Completed 객체가 아니라 현재 작업의 증거인지 확인한다.

학습 Endpoint는 실제 Member의 Pod에 Port Forward한 뒤 GET /runtime으로 확인한다(기본 8298). 전체 Rank에 반복하거나 집계된 TrainingRuntime을 확인한다. Checkpoint HTTP 요청이 접수되었다는 사실을 내구성 있는 Archive의 생성 완료와 동일시하지 않는다.

```bash
# Terminal 1, while the selected training Pod exists:
kubectl --kubeconfig="$AWS_KUBECONFIG" -n training-system port-forward pod/trainer-b-0 18298:8298
# Terminal 2:
curl --fail http://127.0.0.1:18298/runtime
```

suspend:true는 새로운 프레임워크 제어·Checkpoint 동작을 멈추지만 이미 실행 중인 학습이나 VM을 종료하지는 않는다. 실제 중지에는 Run·컨트롤러의 정리 규약을 따르고 소유 VM·요청의 종료를 확인한다. Checkpoint·데이터 PVC는 보관 정책에 따라 보존한다. Namespace 전체 삭제나 Finalizer 제거를 단축 수단으로 사용하지 않는다. 정리 실패는 다음 자원 요청 전에 확인한다.

## 11. FluidCR 이외의 Checkpoint/Restore 시스템을 사용할 경우

커스터마이즈가 필요하다. 현재 연계는 FluidCR의 제어 Endpoint, Checkpoint 리소스·상태 규약, 결과물 Metadata, 분산 정지·재개와 복원 검증을 전제로 한다. 확인한 구현에는 임의의 시스템을 호환되게 만드는 범용 Backend 선택 스위치가 없다.

- Training observation: Rank·World 식별 정보, 현재 Step, 시간, Checkpoint 식별 정보와 재개 후 최신 진전을 제공해야 한다. 다른 통신 규약이면 TrainingRuntime 수집 경로를 변경한다.

- Checkpoint request and completion: Coordinator·Transition의 요청을 새 Backend로 연결한다. 중복 요청에 안전한 Operation ID, 전체 Rank의 일관된 저장, 성공·실패, Timeout과 Durable 완료 증거를 정의한다.

- Artifacts and storage: 저장 Step, 생성 주체, Manifest, Hash, 위치와 내구성 정보를 연결한다. 목적지가 전체 그룹에 대해 동일한 완료 Checkpoint를 읽을 수 있어야 한다.

- Restore execution: 필요한 경우 FluidCR·CRIU 전용 준비, 주입, Archive 복원과 재개 경로를 대체한다. 애플리케이션 Checkpoint 방식은 모델·Optimizer·난수·데이터 위치와 분산 초기화 복원을 명시적으로 처리해야 한다.

- Safety and verification: UID 기반 소유권, 출발지 실행 차단, 대상 실행 허용 조건과 전체 Rank의 복원 후 진전 검사를 유지한다. Backend의 요청 접수·성공 응답만으로 Verified를 만들어서는 안 된다.

- Measurements and failures: 저장·반출시간, Checkpoint Step과 복구시간에 단위·시각을 붙여 제공한다. 부분 실패, 재시도, 오래된 Checkpoint, 결과물 누락과 정리 동작도 검증한다.

구현 방향은 두 가지가 가능하다. 프레임워크가 기대하는 규약을 유지하고 새 Backend로 변환하는 호환 계층을 만들거나, 관련 컨트롤러·CRD가 새 규약을 직접 사용하도록 변경할 수 있다. 이는 앞으로 선택할 구현 방법이며 이미 제공되는 Plug-in이 아니다. 새 Backend 기능과 위 요구사항을 비교한 뒤 결정한다.

구체적으로는 internal/framework/checkpoint*, internal/framework/transition_controller.go, internal/member/runtime.go와 저장·복원 Operator를 FluidCR Runtime·Group-Control 규약과 함께 확인한다. 정상 주기 저장, 계획 교체, 선점 복구, 클러스터 간 Failover를 각각 검증한다. 상위 조율 기능을 재사용한다는 사실만으로 새 Backend의 검증이 완료되는 것은 아니다.

## 12. 권장 확인 순서와 근거 범위

전체 구조는 이 안내서로 이해한 뒤, 프레임워크 정책·Workflow 릴리스 문서, 자원 생성 설정, FluidCR Runtime·Group-Control 및 전체 그룹 복원 규약, PV 연계 안내 순서로 읽는다. 리포지토리 5개의 커밋, 컨테이너 Digest, CRD 버전, Runtime 버전과 배포 설정을 함께 기록한다.

확인한 소스 커밋은 [versions.json](versions.json)에 기록했다. 소스 기준 안내이며 현재 클러스터에서 실행되는 이미지의 검증 결과는 아니다. 문서 갱신이 컨트롤러 배포나 클라우드 자원 생성을 수행하지는 않는다.
