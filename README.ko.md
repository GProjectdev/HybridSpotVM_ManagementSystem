# 하이브리드 학습 프레임워크

[English](README.md) | [한국어](README.ko.md)

Karmada가 관리하는 Kubernetes Member Cluster에서 온프레미스를 우선 사용하는
분산 GPU 학습 프레임워크이다. **퍼블릭클라우드 GPU가 필요한 시점**을 판단하고,
자원 준비, Checkpoint, VM 교체와 복구를 학습 Workload와 함께 조율한다.

## 제공하는 기능

- 온프레미스 GPU를 우선 사용한다. 사용 중이면 허용 대기시간과 클라우드 준비시간을
  고려하여 클라우드 Worker 준비 시점을 결정한다.
- 유효한 Spot 위험·가격 정보로 클라우드 자원 구성을 선택하고 저장 주기를 조율한다.
- 대체 Worker를 준비하고 검증된 Checkpoint로 학습을 복원한 뒤 기존 자원을 반환한다.
- 명시적으로 활성화한 Failover에서 기존 실행 차단과 복원된 전체 DDP 그룹의 진전을 확인한다.

클러스터 선택과 리소스 전파는 Karmada가 수행한다. 이 프레임워크는 학습에 필요한
판단과 복구 조율을 추가하며 Kubernetes를 대체하거나 기존 Karmada의 Fork를 요구하지 않는다.

## 먼저 읽을 문서

- [전체 문서 목차와 보관 문서](docs/README.ko.md)
- [컴포넌트·CRD와 제어 흐름](docs/reference/components-and-crds.ko.md)

- **[한국어 전체 사용 안내](docs/usage/system-guide.ko.md)**:
  구조, 의존 기능, 리포지토리 설정, 사용자 리소스, Workflow, 상태 확인과 커스터마이즈.
- **[English system and repository usage guide](docs/usage/system-guide.md)**
- **[확인한 리포지토리 버전](docs/usage/versions.json)**
- [이전 v6 / NodeRequest README](README.legacy-v6.md)

### 어떤 브랜치를 사용해야 하는가?

이 문서가 설명하는 TrainingRun 기반 구현은
[`feat/onprem-first-training-controllers-20261126`](https://github.com/GProjectdev/HybridSpotVM_ManagementSystem/tree/feat/onprem-first-training-controllers-20261126)
브랜치의 `95123f06c4647d489671978121416d006a99d306` 커밋을 기준으로 확인했다.
기본 브랜치에는 이전 NodeRequest 기반 코드·설치 자료도 있다. 문서를 게시했다고
새 컨트롤러 구현 전체가 `main`에 병합되는 것은 아니다. TrainingRun 사용 시에는
확인한 브랜치·커밋과 이에 맞는 의존 시스템을 사용한다.

이전 `scripts/install-system.py`는 현재 TrainingRun 컨트롤러 전체를 설치하는 도구가 아니다.
이전 명세와 새 이미지를 혼합하지 말고 전체 안내의 사전 조건과 설치 순서를 따른다.

## 컨트롤러별 역할

| 구성요소 | 담당 기능 |
|---|---|
| TrainingRun Controller | 사용자 요구, 배치·실행 상태, 위험·가격을 읽고 클라우드 준비·구성 변경을 판단한다. |
| TrainingCapacity Controller | 자원 생성·관리 시스템으로 요청한 VM을 준비·유지·실행 차단·반환한다. |
| TrainingTransition Controller | 교체·복구 순서, Checkpoint 선택, 복원 전달과 완료 조건을 관리한다. |
| Checkpoint Coordinator | 사용자 설정과 유효한 실행·위험·비용 정보로 저장 시점을 결정하고 요청한다. |
| Spot Risk Collector | 위험 자료를 확인하고 부족한 가용성 이력을 요청하며 설정에 따라 클라우드 가격을 주기적으로 조회한다. |
| TrainingRuntime Controller | Member Pod에서 Rank별 학습 진전과 Checkpoint 증거를 수집한다. |
| Spot Watcher | Spot Node의 AWS 선점 알림을 보고한다. |
| Execution Gate 보조 프로그램 | 현재 Pod UID에 연결된 실행 허가 없이 학습이 시작되지 않도록 한다. |

Capacity는 “요청한 Worker가 준비되었는가”를, Transition은 “학습 그룹을 안전하게
이전하고 기존 자원을 반환할 수 있는가”를 처리한다. 새 VM 준비만으로 기존 학습
그룹을 삭제할 수 있는 것은 아니다.

## 연계 리포지토리

| 리포지토리 | 역할과 사용 방법 |
|---|---|
| [HybridSpotVM_ManagementSystem](https://github.com/GProjectdev/HybridSpotVM_ManagementSystem) | 전체 운영 조율. 현재 정책·Workflow 문서를 읽고 CRD·컨트롤러를 설치한 뒤 StatefulSet과 TrainingRun을 제출한다. |
| [PublicCloud-VM-Provisioner_test](https://github.com/GProjectdev/PublicCloud-VM-Provisioner_test) | 자원 생성·관리. AWS·네트워크·Join·Runtime을 설정하고 TrainingCapacity가 VM별 NodeProvision을 요청한다. |
| [My_FluidCR](https://github.com/GProjectdev/My_FluidCR) | 학습 Launcher·Runtime Hook, 주입, 분산 저장·재개 지원. 호환 Payload·Webhook·Group-Control 이미지와 Node Runtime을 준비한다. |
| [Stateful-Migration-Operator-with-PV](https://github.com/GProjectdev/Stateful-Migration-Operator-with-PV) | 저장·복원 실행. 관리·Member 컨트롤러, 결과물 처리, Admission과 RestoreRequest·RestorePlan을 구성한다. |
| [Karmada_with_PVMigration](https://github.com/GProjectdev/Karmada_with_PVMigration) | 공유 볼륨 연계. 보존되는 공유 NFS의 PV·PVC Metadata와 Binding 증거를 구성하며 Karmada 자체를 교체하지 않는다. |

각 리포지토리는 **[버전 기록](docs/usage/versions.json)의 브랜치·커밋**을 사용한다.
각각의 `main`이 호환되는 한 세트라고 가정하지 않는다. My_FluidCR은 이번 확인에서
GitHub 연결 도구로 조회되지 않아 로컬 체크아웃의 표시된 버전을 확인했다.
해당 리포지토리의 접근 권한이 별도로 필요할 수 있다.

### 환경 설정과 사용자 사용 순서

1. Karmada, 등록된 Member, 네트워크, 공유 저장소와 호환 GPU·Checkpoint Runtime을 준비한다.
2. 제어 주체를 명확히 하여 자원 생성·볼륨·FluidCR·복원 의존 기능을 설치한 뒤
   현재 프레임워크의 CRD와 컨트롤러를 설치한다.
3. 위험·가격 접근과 검토한 자원 생성 Template을 설정한다.
4. 전파 전에 학습 이미지, 데이터 접근, PVC, DDP Service·StatefulSet과
   FluidCR·Execution Gate 조건을 준비한다.
5. Karmada API에 StatefulSet과 TrainingRun을 제출한다. 관측 전용 설정으로 시작하고
   실제 실행·클라우드 사용·Failover를 의도적으로 활성화한다.
6. 컨트롤러 소유의 Capacity·Transition·Runtime·복원 증거를 확인한다.
   Pod Ready만으로 학습이나 복구 성공을 판단하지 않는다.

전체 안내에 관측 전용 TrainingRun 예제와 조회 명령이 있다. VM 생성에는 클라우드 대상,
유효한 인증, 자원 상한과 절대 종료시각이 필요하다. Run을 Suspend해도 이미 실행 중인
학습과 VM이 종료되는 것은 아니다.

## FluidCR 의존성과 다른 Checkpoint/Restore 시스템 사용

**현재 Checkpoint/Restore 연계는 FluidCR에 맞춰져 있다.
다른 Checkpoint/Restore 시스템을 사용하려면 커스터마이즈가 필요하다.**
이미지나 리소스 이름만 바꾸어 연결할 수 없으며 임의의 시스템을 호환시키는 범용 선택 기능은 없다.

새 시스템은 Runtime·진전 정보, 전체 Rank의 일관된 저장 요청, 내구성 있는 결과물 Metadata,
복원·재개 실행, 기존 실행 차단과 복원 후 진전 검증을 제공해야 한다. 호환 계층을
구현하거나 관련 컨트롤러·리소스 규약을 변경해야 한다.
[전체 커스터마이즈 요구사항](docs/usage/system-guide.ko.md#11-fluidcr-이외의-checkpointrestore-시스템을-사용할-경우)을 확인한다.

## 현재 정책과 범위

기본 `desai-group-v2` 정책은 유효한 위험·가격 정보로 전체 Spot 또는 전체 On-Demand를
선택한다. 초기에는 위험·처리율 조건을 사용하고 유효한 관측이 확보된 뒤 복구 비용
조건을 추가한다. 자동 혼합 Spot·OD 최적화나 GPU 대수 자동 확장은 아니다.
Checkpoint 주기는 연구의 취지를 현재 동기식 Backend에 적용하며 논문의 비동기
GPU-to-DRAM 구현 자체를 제공하는 것은 아니다.

가용성 수집은 확인한 프레임워크 브랜치의 `tools/availability/`에 있다.
자료 요청 자체가 유료 GPU 탐침을 허용하지는 않는다.
자료 유효성, API 구분, 정리와 검증은 전체 안내를 확인한다.
