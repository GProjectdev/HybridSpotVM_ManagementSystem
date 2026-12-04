Availability Collection System — request API and bounded AWS probe worker
=======================================================================
Purpose
  A user or Spot Risk Collector requests an operator-configured dataset.
  Requests are idempotent; profiles using the same config/approval share a job.
  Accepting a request does not authorize paid execution. No live credentials,
  resource IDs, or previous paid approvals are included in this directory.

Supported probe backend
  AWS Seoul ap-northeast-2c / apne2-az3 / g5.2xlarge, 1-instance pilot then
  3-instance probes. Researcher-confirmed 32-vCPU Spot quota is an explicit
  conservative backend contract, not a Service Quotas API observation.
  This backend intentionally remains pool-specific. Changing pool, request size
  or quota requires reviewing contract.py, inventory accounting and tests.

Components
  service.py serve: HTTPS + bearer-token PUT /v1/collections/<request SHA256>.
  service.py request: user CLI, same protocol as the Go Collector.
  service.py worker: serialized durable queue, runs one bounded approved job.
  service.py watchdog: independent cleanup-only deadline/heartbeat recovery.
  spotprobe/: recovered November 27 backend, raw SDK journal, failure categories,
  quota reservation, exact ownership cleanup, no implicit launch retry.
  tests/: offline FakeAWS tests and collection queue/evidence tests.

Configure (operator, before live use)
  1. Create a Python venv and pip install -r requirements.txt.
  2. Configure probe.json from config/pilot1.json. All resource/account IDs in
     that example are placeholders. Configure AWS auth and read-only kubeconfigs.
  3. Configure approval.json with explicit start/end/authorized_until, budget,
     max_cycles and stage. Keep approved=false until authorized.
     config_sha256 is spotprobe.model.digest(config); code_sha256 is
     spotprobe.contract.code_sha(). Set researcher_approval_reference.
     Stage B is one 1-instance cycle; C one 3-instance cycle; D/E require prior
     successful pilot and interval evidence. Do not bypass pilot gates.
  4. Set configFile/approvalFile and stateDir in service.json. Restrict file
     permissions; only the operator may edit configs, approvals or state.
  5. Provide TLS certificate/key and a bearer token file (>=24 characters).
     Store the same token in the Collector namespace's Secret. Use trusted CA
     certificates; the client does not disable TLS verification.
  6. Adapt systemd/ paths. Enable the independent watchdog timer before any
     worker. Start API and worker timer only after reviewing the config.
     No unit is installed/enabled automatically by this repository.
  7. Mount AWS read-only credentials into the Go Collector when pricing.source
     is aws. See config/operations/collector-price-iam.json for the two API actions.
     Probe credentials are separate and require provisioning/cleanup permissions.

User request example (non-secret body)
  python service.py request --request-file config/request.example.json \
    --endpoint https://COLLECTION_HOST:8443 --token-file /secure/token \
    --ca-file /secure/ca.crt
  Repeat this command to inspect progress; it cannot create a duplicate paid run.
  python service.py status --config /etc/availability-collection/service.json \
    --job JOB_ID

Collector example
  ../../config/samples/11-spot-risk-profile-collected.yaml
  collection endpoint is a base URL without a trailing slash.
  Server responses include requestId, datasetKey, target, phase, validSamples,
  historySeconds, latestSampleAt, definition and dataSHA256.
  Phases include Queued, Running, Completed, AwaitingAuthorization, Blocked,
  CleanupFailed, InsufficientData, Ready. Ready describes DATA, not a forecast.
  Collector independently checks sample count/span/freshness and then the
  estimator response. The feed must reference availabilityDataSHA256 matching
  the exported trace. Readiness is not achieved by merely returning HTTP 200.

Evidence and estimator connection
  stateDir/runtime/<collection_id>/raw.jsonl: append-only hash-chained SDK/events.
  derived CSV: request outcomes, errors, timestamps, costs, durations, exclusions.
  stateDir/derived/<job_id>/availability.json: only a sufficient latest contiguous
  strict valid sample suffix. No gaps or censored boundaries are bridged.
  Run internal/collector/paper_sarima_feed.py with --input this exported file,
  HTTPS certificate/key, reviewed history settings. The default SARIMA history
  requires four weeks; a short probe does not magically provide four weeks.
  The exporter sets group-proxy metadata and risk_population=1 (no fleet-size
  normalization). The estimator publishes the input hash and hazard basis.
  It remains an availability-decrease proxy, not measured natural preemptions.

Critical validity limits
  SUCCESS means all requested VMs were acquired. It is right-censored supply,
  NOT proof of exactly three available VMs across AWS. Successful probes alone
  cannot satisfy this strict availability input definition. Such a collection
  may finish with InsufficientData; this is expected, not a fabricated zero risk.
  QUOTA_EXCEEDED, PERMISSION_ERROR, CONFIGURATION_ERROR, PRICE_CONSTRAINT,
  TIMEOUT_OR_UNKNOWN and unknown responses never become zero availability.
  Partial counts require actual identified instances and approved measurement
  semantics. Explicit capacity shortage applies only to that pool/time/request.
  All request results stay in raw data. Statistics report all-request and valid
  subset denominators, exclusions, durations, and computable/noncomputable drops.

Stop/recovery
  Worker never overlaps probe cycles. Unclean/unknown outcomes stop new requests.
  Budget reservations persist and are not automatically released. This is an
  operational spending guard, not an AWS billing hard cap.
  Watchdog only stops the recorded process identity and invokes ownership-checked
  cleanup. On restart, an interrupted Running job is cleaned and marked Blocked;
  it is not silently resumed or reauthorized. CleanupFailed blocks the queue.
  The independent watchdog and worker host must remain available. No script can
  guarantee cleanup during total host/account/network loss; operator recovery
  is still needed. Preserve raw evidence and never delete unrelated Member GPUs.

Validation (no AWS calls)
  python -m unittest discover -s tests -v

Provenance
  spotprobe Python modules adapted from graduate/Final/spot_collection_20261127.
  Original experiment files, frozen manifests, approvals and raw data unchanged.
