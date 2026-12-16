# 문서 안내

[English](README.md) | [한국어](README.ko.md)

현재 **TrainingRun** 사용 안내부터 읽는다. 프레임워크 구현은 **main / v8.0**에
통합했다. 외부 의존 시스템의 브랜치·고정 커밋은
[usage/versions.json](usage/versions.json)에 있으며 각 저장소의 릴리스 이력과 구분한다.

## 현재 사용 안내

- [시스템 개요 및 리포지토리 사용 안내 — 한국어](usage/system-guide.ko.md)
- [System overview and repository usage — English](usage/system-guide.md)
- [확인한 소스 버전](usage/versions.json)

컨트롤러별 제어 범위, 사전 조건, 사용자 리소스, 상태 확인과 커스터마이즈를 설명한다.
현재 Checkpoint/Restore 연계는 FluidCR을 대상으로 하므로 다른 시스템에는 커스터마이즈가 필요하다.

## 컴포넌트와 API 리소스

- [컴포넌트·CRD와 제어 흐름 — 한국어](reference/components-and-crds.ko.md)
- [Controllers, CRDs and control flow — English](reference/components-and-crds.md)

각 리소스의 생성 주체, spec·status 갱신 주체, 컨트롤러가 읽는 필드와
학습 작업의 동작 순서를 이해하려면 이 문서부터 읽는다.

## 운영 문서

- [제한된 인증정보의 갱신·복구](operations/credential-rotation-operations.md)
- [학습 완료와 소유 자원 정리](operations/framework-completion.md)
- [Management API 네트워크 사전 점검](operations/framework-network-preflight.txt)

각 문서에는 적용 범위가 있다. 네트워크 예시와 배포별 인증 설정을 실제 설치 환경과 맞춰 확인한다.

## 현재 릴리스 변경 기록

- [v8.0: Transition이 전환 전체 제어](releases/v8.0.ko.md)
- [v8.0 검증 범위와 결과](releases/v8.0-validation.ko.md)

- [v7.0: 전체 그룹 자원 정책](releases/v7.0-policy-release.txt)
- [v7.0.1: TrainingRun 상태 보고](releases/v7.0.1-status-publication.txt)
- [12월 4일: 위험 자료 요청·가격·Checkpoint 계산](releases/workflow-update-20261204.txt)

## 이전 문서

[보관 문서 목차](archive/README.md)에서 이전 아키텍처, 설치·복구 안내, 평가, 데모와
변경 기록을 찾을 수 있다. 문서는 당시 전제와 내용을 유지하며 TrainingPolicy,
NodeRequest, Partial Restore, 이전 이미지나 대체된 실험을 설명할 수 있다.
현재 설치 안내로 사용하지 않는다. 과거 문서의 원래 언어도 유지했다.

## 이동한 파일 찾기

- [이전 경로 → 새 경로 표](MOVED.md)
- [기계 판독용 경로 대응표](path-map.json)
- `fixtures/`의 입력·증거 예시는 기존 위치를 유지한다.

이번 정리에서 동결된 실험 Manifest, 실행 기록과 결과 데이터는 수정하지 않았다.
해당 기록에 있는 경로는 당시 구조이므로 현재 문서를 찾을 때에는 경로 대응표를 사용한다.
