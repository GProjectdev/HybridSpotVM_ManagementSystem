# Documentation

[English](README.md) | [한국어](README.ko.md)

Start with the current **TrainingRun** guides. The framework implementation is
in **main / v8.0**. External dependency branches and pinned commits are recorded
in [usage/versions.json](usage/versions.json); those repositories retain their
separate release histories.

## Current usage

- [System overview and repository usage — English](usage/system-guide.md)
- [시스템 개요 및 리포지토리 사용 안내 — 한국어](usage/system-guide.ko.md)
- [Reviewed source versions](usage/versions.json)

The guides explain controller ownership, prerequisites, user resources, status
checks and customization. The checkpoint/restore integration currently targets
FluidCR; another backend requires customization.

## Components and API resources

- [Controllers, CRDs and control flow — English](reference/components-and-crds.md)
- [컴포넌트·CRD와 제어 흐름 — 한국어](reference/components-and-crds.ko.md)

Use this reference to follow who creates each resource, who writes its spec/status,
which fields a controller reads, and how a training job moves through the system.

## Operations

- [Scoped credential rotation and recovery](operations/credential-rotation-operations.md)
- [Application completion and owned-resource cleanup](operations/framework-completion.md)
- [Management API network preflight](operations/framework-network-preflight.txt)

These are scoped operational notes. Network examples and deployment-specific
credential settings must be checked against the actual installation.

## Current release notes

- [v8.0: Transition-owned orchestration](releases/v8.0.md)
- [v8.0 validation scope and results](releases/v8.0-validation.md)

- [v7.0: whole-group resource policy](releases/v7.0-policy-release.txt)
- [v7.0.1: TrainingRun status publication](releases/v7.0.1-status-publication.txt)
- [December 4: risk-data requests, pricing and checkpoint calculation](releases/workflow-update-20261204.txt)

## Historical material

[Archive index](archive/README.md) groups earlier architecture, setup/recovery,
evaluation, demo and release documents. They retain their original operating
assumptions and may refer to TrainingPolicy, NodeRequest, partial restore, older
images, or superseded experiments. They are not the current installation guide.
Historical documents remain in their original language.

## Finding moved files

- [Old-to-new path table](MOVED.md)
- [Machine-readable path map](path-map.json)
- `fixtures/` retains its input/evidence examples in place.

Frozen experiment manifests, execution records and result data were not rewritten
as part of this reorganization. Paths recorded in those artifacts describe their
original layout; use the path map when locating the corresponding document now.
