import unittest
from window_accounting import account


class AccountingTests(unittest.TestCase):
    def window(self):
        return dict(run_id='x', world_size=2, start_unix_seconds=1000, end_unix_seconds=1100)

    def row(self, time, steps, epoch='a', phase='Running'):
        return dict(run_id='x', world_size=2, observed_unix_seconds=time,
                    incarnation=epoch, membership_verified=True, phase=phase,
                    ranks=[dict(rank=i, pod_uid=epoch+str(i), global_step=s, observed_unix_seconds=time) for i, s in enumerate(steps)])

    def test_post_cutoff_updates_excluded(self):
        result = account(self.window(), [self.row(1000, [1, 1]), self.row(1099, [50, 49]), self.row(1101, [51, 51])], 'completed', 8)
        self.assertEqual(result['netRetainedSteps'], 48)
        self.assertEqual(result['postCutoffObservationsExcluded'], 1)

    def test_rollback_not_peak_or_sum(self):
        result = account(self.window(), [self.row(1000, [1, 1]), self.row(1050, [100, 100]), self.row(1099, [30, 30], 'b')], 'completed', 8)
        self.assertEqual(result['netRetainedSteps'], 29)
        self.assertEqual(result['endIncarnation'], 'b')

    def test_recovering_at_cutoff_does_not_claim_old_steps(self):
        rows = [self.row(1000, [1, 1]), self.row(1090, [100, 100]), self.row(1099, [], 'b', 'Recovering')]
        self.assertEqual(account(self.window(), rows, 'completed', 8)['status'], 'INCOMPLETE')

    def test_missing_rank_or_stale_sample_incomplete(self):
        for end in [self.row(1099, [9]), self.row(1060, [9, 9])]:
            self.assertEqual(account(self.window(), [self.row(1000, [1, 1]), end], 'completed', 8)['status'], 'INCOMPLETE')

    def test_wrong_run_not_silently_dropped(self):
        row = self.row(1000, [1, 1]);row['run_id'] = 'other'
        with self.assertRaises(ValueError):account(self.window(), [row], 'completed', 8)

    def test_failed_run_no_performance(self):
        result = account(self.window(), [], 'failed', 8)
        self.assertEqual(result['status'], 'ERROR_ONLY')
        self.assertNotIn('netRetainedSteps', result)

    def test_negative_net_progress_is_preserved(self):
        result = account(self.window(), [self.row(1000, [10, 10]), self.row(1099, [2, 2], 'b')], 'completed', 8)
        self.assertEqual(result['netRetainedSteps'], -8)


if __name__ == '__main__':unittest.main()
