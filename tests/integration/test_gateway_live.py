"""Local checks for the live harness's selection and destructive cleanup guards."""
import importlib.util
import pathlib
import tempfile
import types
import unittest

spec = importlib.util.spec_from_file_location("gateway_live", pathlib.Path(__file__).with_name("gateway_live.py"))
live = importlib.util.module_from_spec(spec)
spec.loader.exec_module(live)


class IntegrationGuards(unittest.TestCase):
    def test_membership_excludes_unknown_unready_and_terminating(self):
        endpoint = lambda uid, conditions: {"targetRef": {"uid": uid}, "conditions": conditions}
        slices = [{"endpoints": [endpoint("ready", {"ready": True}), endpoint("unknown", {}),
                                 endpoint("unready", {"ready": False}), endpoint("ending", {"ready": True, "terminating": True})]}]
        self.assertEqual(live.eligible_uids(slices), {"ready"})
        pod = {"metadata": {"annotations": {"ai.dhiraj.io/workload-name": "a"}}, "status": {"conditions": [{"type": "Ready", "status": "True"}]}}
        self.assertEqual(live.ready_pods([pod], "a"), [pod])
        pod["metadata"]["deletionTimestamp"] = "now"
        self.assertEqual(live.ready_pods([pod], "a"), [])

    def test_wrong_namespace_uid_prevents_delete_and_capacity_restore(self):
        with tempfile.TemporaryDirectory() as directory:
            test = live.Live(pathlib.Path(directory) / "run")
            test.namespace_uid = "owned-uid"
            test.platform_changed = True
            calls = []
            test.get = lambda *args, **kwargs: {"metadata": {"uid": "someone-else", "labels": {"ai.dhiraj.io/integration-run": test.ns}}}
            def kubectl(*args, **kwargs):
                calls.append(args)
                return types.SimpleNamespace(stdout="namespace/" + test.ns)
            test.k = kubectl
            test.h = lambda *args, **kwargs: self.fail("attempted platform mutation before safe cleanup")
            errors = test.cleanup()
            self.assertTrue(any("ownership changed" in error for error in errors))
            self.assertTrue(any("refusing to shrink" in error for error in errors))
            self.assertFalse(any(args[0] == "delete" for args in calls))


if __name__ == "__main__":
    unittest.main()
