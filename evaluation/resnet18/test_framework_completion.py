import os
import unittest
from unittest.mock import Mock, patch

import train_resnet18 as train


class CompletionTests(unittest.TestCase):
    def test_framework_returns_to_launcher_after_evidence(self):
        backend, events = Mock(), Mock()
        with patch.dict(os.environ, {'FLUIDCR_HOLD_ON_COMPLETE': '1'}), patch.object(train.time, 'sleep') as sleep:
            train.hold_completed(backend, events, 123)
        backend.cancel_checkpoint_watchdog.assert_called_once_with()
        events.emit.assert_called_once_with('completed', 123)
        sleep.assert_not_called()

    def test_legacy_still_holds_for_old_collector(self):
        backend, events = Mock(), Mock()
        with patch.dict(os.environ, {'FLUIDCR_HOLD_ON_COMPLETE': '0'}), patch.object(train.time, 'sleep', side_effect=InterruptedError):
            with self.assertRaises(InterruptedError):
                train.hold_completed(backend, events, 123)
        events.emit.assert_called_once_with('completed', 123)


if __name__ == '__main__':
    unittest.main()
