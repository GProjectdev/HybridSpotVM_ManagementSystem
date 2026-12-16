"""Externally anchored timed observation, shared across full-group restore.
The control file is immutable and lives outside checkpoint output directories.
No timer is restarted after Restore. The runner's independent watchdog remains
responsible for a stalled group that cannot reach an optimizer safe boundary.
"""
import json
import math
import time

STEP_COUNTER_LIMIT = 2**63 - 1  # implementation bound, not a learning target


def step_limit(config):
    return STEP_COUNTER_LIMIT if getattr(config, 'observation_control', None) else config.goal_steps


def validate_window(data, run_id, world_size):
    if (data.get('schema_version') != 1 or data.get('run_id') != run_id
            or data.get('world_size') != world_size or data.get('clock') != 'UTC-unix-seconds'):
        raise ValueError('observation control identity mismatch')
    start, end = data.get('start_unix_seconds'), data.get('end_unix_seconds')
    if any(type(x) not in (int, float) or not math.isfinite(x) for x in (start, end)):
        raise ValueError('finite absolute observation timestamps required')
    if not 0 < start < end or not 60 <= end-start <= 18000:
        raise ValueError('observation length must be in [60,18000] seconds')
    return data


class WindowBoundary:
    """Exactly one additional collective per timed-run optimizer update.

    Both experimental arms must use the same hook; this overhead is measured.
    Legacy step-bounded runs do not instantiate this class or add collectives.
    """
    def __init__(self, config, torch, device, events):
        self.config, self.torch, self.device, self.events = config, torch, device, events
        self.control = None
        self.wait_started = time.monotonic()

    def local_code(self, now):
        if self.control is None:
            try:
                with open(self.config.observation_control, encoding='utf-8') as f:
                    self.control = validate_window(json.load(f), self.config.run_id, self.config.world_size)
            except FileNotFoundError:
                return 2 if time.monotonic()-self.wait_started > 120 else 0
        if now < self.control['start_unix_seconds']-2:
            raise ValueError('window starts in the future or clock moved backwards')
        return 1 if now >= self.control['end_unix_seconds'] else 0

    def reached(self, step):
        code = 0
        if self.config.rank == 0:
            try:
                code = self.local_code(time.time())
            except (OSError, ValueError, TypeError, KeyError):
                code = 2
        # Rank 0 conveys failures too, so peers do not wait for a collective
        # after rank 0 has raised a configuration exception.
        decision = self.torch.tensor([code], dtype=self.torch.int64, device=self.device)
        self.torch.distributed.broadcast(decision, src=0)
        code = int(decision.item())
        if code == 2:
            raise RuntimeError('timed observation control missing/invalid; abort all ranks')
        if code == 1:
            self.events.emit('window_closed', step, boundary='post_optimizer_update',
                             performance_cutoff='external absolute end; discard post-cutoff updates')
            return True
        return False
