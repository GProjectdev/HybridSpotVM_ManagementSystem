"""Step-bounded model DDP workloads using the injected FluidCR backend."""

import argparse
from dataclasses import asdict, dataclass
from datetime import datetime, timedelta, timezone
import hashlib
import json
import math
import os
import random
import re
import signal
import sys
import time
import uuid


@dataclass(frozen=True)
class Config:
    run_id: str
    goal_steps: int
    batch_size: int
    seed: int
    data_root: str
    rank: int
    world_size: int
    local_rank: int
    device: str
    learning_rate: float
    momentum: float
    weight_decay: float
    model: str = "resnet18"
    model_root: str = "/models/gpt2"
    sequence_length: int = 512
    observation_control: str = None


def parse_config(argv=None, environ=None):
    env = os.environ if environ is None else environ
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--model", choices=("resnet18", "resnet50", "gpt2"), default=env.get("EVAL_MODEL", "resnet18"))
    parser.add_argument("--model-root", default=env.get("EVAL_MODEL_ROOT", "/models/gpt2"))
    parser.add_argument("--sequence-length", type=int, default=env.get("EVAL_SEQUENCE_LENGTH", "512"))
    parser.add_argument("--run-id", default=env.get("EVAL_RUN_ID", ""))
    parser.add_argument("--observation-control", default=env.get("EVAL_OBSERVATION_CONTROL"))
    parser.add_argument("--goal-steps", type=int, default=env.get("EVAL_GOAL_STEPS", "10000"))
    parser.add_argument("--batch-size", type=int, default=env.get("EVAL_BATCH_SIZE", "128"))
    parser.add_argument("--seed", type=int, default=env.get("EVAL_SEED", "42"))
    parser.add_argument("--data-root", default=env.get("EVAL_DATA_ROOT"))
    parser.add_argument("--device", choices=("cuda", "cpu"), default="cuda")
    parser.add_argument("--learning-rate", type=float, default=env.get("EVAL_LEARNING_RATE"))
    parser.add_argument("--momentum", type=float, default=env.get("EVAL_MOMENTUM", "0.9"))
    parser.add_argument("--weight-decay", type=float, default=env.get("EVAL_WEIGHT_DECAY", "0.0005"))
    args = parser.parse_args(argv)
    if args.model not in ("resnet18", "resnet50", "gpt2") or not 2 <= args.sequence_length <= 1024:
        parser.error("invalid model or sequence length (must be in [2, 1024])")
    if args.data_root is None:
        args.data_root = "/datasets/wikitext103-tokenized" if args.model == "gpt2" else "/datasets/cifar10"
    if args.learning_rate is None:
        args.learning_rate = 5e-5 if args.model == "gpt2" else 0.1
    try:
        rank, world = int(env["RANK"]), int(env["WORLD_SIZE"])
        local = int(env.get("LOCAL_RANK", "0"))
    except (KeyError, ValueError):
        parser.error("RANK and WORLD_SIZE must be explicit integers; LOCAL_RANK defaults to 0")
    if not re.fullmatch(r"[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}", args.run_id):
        parser.error("EVAL_RUN_ID/--run-id must match the collector's 1-128 character run identifier")
    if args.observation_control:
        if args.goal_steps != 0 or not os.path.isabs(args.observation_control):
            parser.error("timed observation requires explicit goal-steps=0 and an absolute control-file path")
    elif args.goal_steps < 1:
        parser.error("goal steps must be positive for step-bounded training")
    if args.batch_size < 1:
        parser.error("per-rank batch size must be positive")
    if not 0 <= args.seed < 2**32:
        parser.error("seed must be in [0, 2**32)")
    if world < 1 or not 0 <= rank < world or local < 0:
        parser.error("invalid distributed rank/world size")
    if (not math.isfinite(args.learning_rate) or args.learning_rate <= 0
            or not math.isfinite(args.momentum) or not 0 <= args.momentum < 1
            or not math.isfinite(args.weight_decay) or args.weight_decay < 0):
        parser.error("invalid SGD hyperparameters")
    return Config(**vars(args), rank=rank, world_size=world, local_rank=local)


class Events:
    def __init__(self, config, stream=None):
        self.config = config
        self.stream = sys.stdout if stream is None else stream
        self.attempt_id = uuid.uuid4().hex
        os.environ["EVAL_ATTEMPT_ID"] = self.attempt_id

    def emit(self, event, global_step, **fields):
        if event not in {"worker_started", "restored", "step", "completed",
                         "restore_audit_fresh", "restore_audit", "update_audit", "completion_audit", "window_closed"}:
            raise ValueError("unknown evaluation event")
        if type(global_step) is not int or global_step < 0:
            raise ValueError("global_step must be a nonnegative integer")
        record = dict(fields)
        if self.config.observation_control:
            record["termination_mode"] = "externally_anchored_observation_window"
            record["goal_steps_is_learning_target"] = False
        record.update(
            timestamp=datetime.now(timezone.utc).isoformat(timespec="milliseconds").replace("+00:00", "Z"),
            global_step=global_step, rank=self.config.rank,
            run_id=self.config.run_id, event=event,
            attempt_id=self.attempt_id, world_size=self.config.world_size,
            goal_steps=self.config.goal_steps, batch_size=self.config.batch_size,
        )
        print("EVAL_EVENT " + json.dumps(record, sort_keys=True, allow_nan=False),
              file=self.stream, flush=True)


class StepBatchSampler:
    """Reconstruct a rank's batches directly from completed optimizer steps."""

    def __init__(self, size, batch_size, world_size, rank, seed, start_step, goal_steps):
        if size < 1 or batch_size < 1 or world_size < 1 or not 0 <= rank < world_size:
            raise ValueError("invalid sampler dimensions")
        if not 0 <= start_step <= goal_steps:
            raise ValueError("invalid sampler step range")
        self.steps_per_epoch = size // (batch_size * world_size)
        if not self.steps_per_epoch:
            raise ValueError("dataset must contain at least one full global batch")
        self.size, self.batch_size, self.world_size = size, batch_size, world_size
        self.rank, self.seed = rank, seed
        self.start_step, self.goal_steps = start_step, goal_steps

    def __len__(self):
        return self.goal_steps - self.start_step

    def __iter__(self):
        cached_epoch, indices = None, None
        for step in range(self.start_step, self.goal_steps):
            epoch, batch = divmod(step, self.steps_per_epoch)
            if epoch != cached_epoch:
                indices = list(range(0, self.size))
                random.Random(f"order:{self.seed}:{epoch}").shuffle(indices)
                cached_epoch = epoch
            offset = (batch * self.world_size + self.rank) * self.batch_size
            yield [(epoch, index) for index in indices[offset:offset + self.batch_size]]


def augmentation_parameters(seed, epoch, index):
    rng = random.Random(f"augment:{seed}:{epoch}:{index}")
    return rng.randrange(9), rng.randrange(9), rng.random() < 0.5


class TrainingData:
    def __init__(self, dataset, seed):
        self.dataset, self.seed = dataset, seed

    def __len__(self):
        return len(self.dataset)

    def __getitem__(self, key):
        from torchvision.transforms import functional as functional

        epoch, index = key
        image, label = self.dataset[index]
        top, left, flip = augmentation_parameters(self.seed, epoch, index)
        image = functional.crop(functional.pad(image, 4), top, left, 32, 32)
        if flip:
            image = functional.hflip(image)
        image = functional.normalize(functional.to_tensor(image),
                                     (0.4914, 0.4822, 0.4465), (0.2470, 0.2435, 0.2616))
        return image, label


def contract_digest(config, dataset_size):
    contract = asdict(config)
    if not config.observation_control:
        contract.pop("observation_control")
    for key in ("rank", "local_rank", "data_root"):
        contract.pop(key)
    for key in ("model", "model_root", "sequence_length"):
        contract.pop(key)
    contract.update(dataset="cifar10-train", dataset_size=dataset_size,
                    model=config.model + "-cifar-stem", data_recipe="step-shuffle-crop-flip-v1")
    return hashlib.sha256(json.dumps(contract, sort_keys=True).encode("utf-8")).digest()


def resumed_step(fluidcr, optimizer, goal_steps):
    # The actual backend installs this attribute at optimizer construction.
    if not hasattr(optimizer, "_fluidcr_step"):
        raise RuntimeError("FluidCR optimizer hook is not active")
    step = fluidcr.global_step(optimizer)
    if type(step) is not int or not 0 <= step <= goal_steps:
        raise RuntimeError("restored optimizer step is outside this run's goal")
    return step


def train_updates(config, fluidcr, torch, model, optimizer, loader, device, events, audit=None):
    from observation_window import step_limit
    step = resumed_step(fluidcr, optimizer, step_limit(config))
    resume_evidence_pending = step > 0 and os.environ.get("EVAL_LIFECYCLE_EVENTS") == "1"
    if not config.observation_control and step == config.goal_steps:
        return step
    from observation_window import WindowBoundary
    window = WindowBoundary(config, torch, device, events) if config.observation_control else None
    model.train()
    started = time.monotonic()
    # Implicit iteration bypasses FluidCR's builtins.iter/enumerate skip patches.
    # The batch sampler already starts at the restored step; never skip twice.
    for images, labels in loader:
        images, labels = images.to(device), labels.to(device)
        if audit is not None:
            audit.before(images, labels)
        optimizer.zero_grad(set_to_none=True)
        if config.model == "gpt2":
            loss = model(input_ids=images, labels=labels, use_cache=False).loss
        else:
            loss = torch.nn.functional.cross_entropy(model(images), labels)
        loss_value = float(loss.detach().item())
        if not math.isfinite(loss_value):
            raise RuntimeError("non-finite training loss")
        loss.backward()
        if audit is not None:
            audit.gradients()
        optimizer.step()
        completed = resumed_step(fluidcr, optimizer, step_limit(config))
        if completed != step + 1:
            raise RuntimeError("FluidCR must advance exactly one step per optimizer update")
        step = completed
        if audit is not None:
            audit.after(step)
        token_fields = {}
        if config.model == "gpt2":
            samples = step * config.batch_size * config.world_size
            token_fields = dict(tokens_seen=samples * config.sequence_length,
                                loss_tokens_seen=samples * (config.sequence_length - 1))
        events.emit("step", step, loss=loss_value, **token_fields,
                    step_seconds=time.monotonic() - started,
                    samples_seen=step * config.batch_size * config.world_size)
        if resume_evidence_pending:
            try:
                from fluidcr.evaluation import emit as evaluation_emit
                from fluidcr.ctrl import restore_checkpoint_binding, _read_status, _default_checkpoint_path
                binding = restore_checkpoint_binding() or _read_status(_default_checkpoint_path())
                evaluation_emit('training_resumed', step, binding.get('checkpointID', ''))
            except Exception:
                # Missing evidence remains missing; never change recovery behavior.
                pass
            resume_evidence_pending = False
        if window is not None and window.reached(step):
            return step
        if step == config.goal_steps:
            return step
        started = time.monotonic()
    raise RuntimeError("data stream ended before the goal")


def hold_completed(fluidcr, events, step):
    # Legacy collectors keep the trainer alive. The framework launcher instead
    # needs the application to exit(0), then holds the container itself and
    # publishes the Pod-UID-bound completion receipt. Never hold both layers.
    if hasattr(signal, "SIGUSR1"):
        signal.signal(signal.SIGUSR1, signal.SIG_IGN)
    fluidcr.cancel_checkpoint_watchdog()
    events.emit("completed", step)
    if os.environ.get("FLUIDCR_HOLD_ON_COMPLETE") == "1":
        return
    while True:
        time.sleep(30)


def main(argv=None):
    config = parse_config(argv)
    events = Events(config)
    events.emit("worker_started", 0, pid=os.getpid(), seed=config.seed)
    os.environ.setdefault("CUBLAS_WORKSPACE_CONFIG", ":4096:8")
    # Also set these in the image, before the launcher's sitecustomize executes.
    for name in ("ENUMERATE", "ITER", "EPOCH_RANGE"):
        os.environ[f"FLUIDCR_DISABLE_{name}_PATCH"] = "1"
    os.environ["FLUIDCR_DISTRIBUTED"] = "1"

    import fluidcr
    import numpy as np
    import torch
    import torch.distributed as dist
    from torch.nn.parallel import DistributedDataParallel
    from torch.utils.data import DataLoader

    random.seed(config.seed)
    np.random.seed(config.seed)
    torch.manual_seed(config.seed)
    torch.use_deterministic_algorithms(True)
    torch.backends.cudnn.benchmark = False
    torch.backends.cudnn.deterministic = True
    torch.backends.cuda.matmul.allow_tf32 = False
    torch.backends.cudnn.allow_tf32 = False
    if config.device == "cuda":
        if not torch.cuda.is_available():
            raise RuntimeError("CUDA is required unless --device cpu is explicit")
        torch.cuda.set_device(config.local_rank)
        device = torch.device("cuda", config.local_rank)
    else:
        device = torch.device("cpu")
    dist.init_process_group(backend="nccl" if config.device == "cuda" else "gloo",
                            rank=config.rank, world_size=config.world_size,
                            timeout=timedelta(minutes=10))
    # Data must be staged before the timed run, avoiding network/download races.
    if config.model == "gpt2":
        try:
            from train_gpt2 import load_workload, workload_digest
        except ModuleNotFoundError as exc:
            if exc.name != "train_gpt2":
                raise
            from pathlib import Path
            sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "gpt2"))
            from train_gpt2 import load_workload, workload_digest
        model, dataset = load_workload(config)
        digest = workload_digest(config, dataset)
    else:
        from torchvision.datasets import CIFAR10
        from torchvision.models import resnet18, resnet50
        dataset = TrainingData(CIFAR10(config.data_root, train=True, download=False), config.seed)
        model = (resnet50 if config.model == "resnet50" else resnet18)(weights=None, num_classes=10)
        model.conv1 = torch.nn.Conv2d(3, 64, kernel_size=3, stride=1, padding=1, bias=False)
        model.maxpool = torch.nn.Identity()
        digest = contract_digest(config, len(dataset))
    expected_contract = torch.tensor(list(digest), dtype=torch.uint8)
    model.register_buffer("_evaluation_contract", expected_contract.clone())
    model = model.to(device)
    if config.model == "gpt2":
        model.tie_weights()
    # FluidCR loads model, optimizer momentum, RNG, and step count here.
    if config.model == "gpt2":
        optimizer = torch.optim.AdamW(model.parameters(), lr=config.learning_rate,
                                     weight_decay=config.weight_decay)
    else:
        optimizer = torch.optim.SGD(model.parameters(), lr=config.learning_rate,
                                   momentum=config.momentum, weight_decay=config.weight_decay)
    from observation_window import step_limit
    step = resumed_step(fluidcr, optimizer, step_limit(config))
    if not torch.equal(model._evaluation_contract.cpu(), expected_contract):
        raise RuntimeError("checkpoint run/configuration does not match EVAL_* settings")
    audit = None
    if os.environ.get("EVAL_RESTORE_AUDIT") == "1":
        from restore_audit import RestoreAudit
        audit = RestoreAudit(model, optimizer, step, events)
    # Restore before DDP's rank-0 broadcast, including when rank 0 is the
    # replacement. Survivors rebuild DDP inside the FluidCR optimizer hook;
    # they do not repeat main(), so no startup-only collectives may follow.
    model = DistributedDataParallel(model,
                                    device_ids=[config.local_rank] if config.device == "cuda" else None)
    if step > 0:
        events.emit("restored", step)
    sampler = StepBatchSampler(len(dataset), config.batch_size, config.world_size,
                               config.rank, config.seed, step, step_limit(config))
    fluidcr.set_steps_per_epoch(sampler.steps_per_epoch)
    # A private loader generator prevents iterator construction consuming the
    # model's restored torch RNG stream. Augmentation has its own per-item RNG.
    generator = torch.Generator().manual_seed(config.seed + config.rank)
    loader = DataLoader(dataset, batch_sampler=sampler, num_workers=0, generator=generator)
    step = train_updates(config, fluidcr, torch, model, optimizer, loader, device, events, audit=audit)
    dist.barrier()
    if os.environ.get('EVAL_COMPLETION_AUDIT') == '1':
        from restore_audit import fingerprint
        finite = all(bool(torch.isfinite(p).all()) for p in model.parameters())
        events.emit('completion_audit', step, model_sha256=fingerprint(dict(model.module.named_parameters()) if config.model == "resnet50" else model.module.state_dict()),
                    model_digest_scope="parameters" if config.model == "resnet50" else "state_dict",
                    rank_local_buffers_sha256=fingerprint(dict(model.module.named_buffers())),
                    optimizer_sha256=fingerprint(optimizer.state_dict()),
                    data_contract_sha256=fingerprint(model.module._evaluation_contract), passed=finite)
        if not finite:
            raise RuntimeError('nonfinite final model')
    hold_completed(fluidcr, events, step)


if __name__ == "__main__":
    main()
