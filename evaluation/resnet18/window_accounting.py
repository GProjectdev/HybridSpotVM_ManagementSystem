"""Conservative accounting of UID-bound common-step observations.

Input comes from the collector, not inferred from container exit codes. Each
observation must bind an externally verified, current full-group incarnation.
This module does not authenticate a collector or certify a formal experiment.
Missing evidence produces an incomplete result, never synthetic progress.
"""
import argparse
import json
import math
from pathlib import Path


def numeric(value):
    return type(value) in (int, float) and math.isfinite(value)


def account(window, observations, outcome, global_batch_size, max_age_seconds=30):
    start, end = window['start_unix_seconds'], window['end_unix_seconds']
    world, run_id = window['world_size'], window['run_id']
    if not numeric(start) or not numeric(end) or not 0 < start < end:
        raise ValueError('absolute window required')
    if type(world) is not int or world < 1 or type(global_batch_size) is not int or global_batch_size < 1:
        raise ValueError('positive world and batch size required')
    if not numeric(max_age_seconds) or max_age_seconds <= 0:
        raise ValueError('positive observation age bound required')
    if outcome != 'completed':
        return {'status': 'ERROR_ONLY', 'analyzePerformance': False,
                'reason': 'failed, interrupted or unfinished Run: error/cost/cleanup evidence only'}
    rows = []
    for sample in observations:
        if sample['run_id'] != run_id or sample['world_size'] != world:
            raise ValueError('observation identity mismatch')
        at = sample['observed_unix_seconds']
        if not numeric(at):
            raise ValueError('finite observation timestamp required')
        if not sample.get('incarnation') or sample.get('membership_verified') is not True:
            raise ValueError('verified incarnation required')
        rows.append(sample)
    rows.sort(key=lambda row: row['observed_unix_seconds'])
    if len({r['observed_unix_seconds'] for r in rows}) != len(rows):
        raise ValueError('ambiguous duplicate observation timestamp')

    def at_boundary(boundary):
        candidates = [r for r in rows if r['observed_unix_seconds'] <= boundary]
        if not candidates:
            raise ValueError('no observation at/before boundary')
        row = candidates[-1]
        if boundary-row['observed_unix_seconds'] > max_age_seconds:
            raise ValueError('boundary evidence stale')
        # A known recovery in progress invalidates the old high-water mark.
        if row.get('phase') != 'Running':
            raise ValueError('group not running at boundary; do not reuse pre-failure progress')
        ranks = row['ranks']
        if len(ranks) != world or {r['rank'] for r in ranks} != set(range(world)):
            raise ValueError('incomplete rank membership')
        if len({r['pod_uid'] for r in ranks}) != world or any(not r['pod_uid'] for r in ranks):
            raise ValueError('unique live Pod UIDs required')
        for rank in ranks:
            step, seen = rank['global_step'], rank['observed_unix_seconds']
            if type(step) is not int or step < 0 or not numeric(seen) or not 0 <= boundary-seen <= max_age_seconds:
                raise ValueError('invalid or stale rank progress')
        return min(r['global_step'] for r in ranks), row
    try:
        initial, before = at_boundary(start)
        final, after = at_boundary(end)
    except (ValueError, KeyError, TypeError) as exc:
        return {'status': 'INCOMPLETE', 'analyzePerformance': False, 'reason': str(exc)}
    return {
        'status': 'OBSERVED_BOUNDARY_ESTIMATE', 'evidenceClass': 'Measured',
        'formalEligibilityCertified': False,
        'accounting': 'last verified retained common step at each boundary; not a high-water mark or sum of re-executed steps',
        'boundaryPrecisionSeconds': max_age_seconds,
        'startCommonStep': initial, 'endCommonStep': final,
        'netRetainedSteps': final-initial,
        'netRetainedSamples': (final-initial)*global_batch_size,
        'netSamplesPerSecond': (final-initial)*global_batch_size/(end-start),
        'startIncarnation': before['incarnation'], 'endIncarnation': after['incarnation'],
        'observationSeconds': end-start,
        'postCutoffObservationsExcluded': sum(r['observed_unix_seconds'] > end for r in rows),
        'limitation': 'sampling uncertainty applies to both boundaries; rollback may make net progress negative; terminal success/durability and cleanup require separate audits',
    }


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--window', required=True)
    parser.add_argument('--observations', required=True)
    parser.add_argument('--outcome', choices=['completed', 'failed', 'interrupted', 'unfinished'], required=True)
    parser.add_argument('--global-batch-size', type=int, required=True)
    parser.add_argument('--output', required=True)
    args = parser.parse_args()
    result = account(json.loads(Path(args.window).read_text()),
                     [json.loads(line) for line in Path(args.observations).read_text().splitlines() if line.strip()],
                     args.outcome, args.global_batch_size)
    with Path(args.output).open('x') as stream:
        json.dump(result, stream, indent=2, allow_nan=False)


if __name__ == '__main__':
    main()
