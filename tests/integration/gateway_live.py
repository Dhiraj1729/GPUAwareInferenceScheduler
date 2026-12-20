#!/usr/bin/env python3
"""Guarded live gateway acceptance. Uses only the owned project context."""
import argparse
import concurrent.futures
import copy
import csv
import datetime
import json
import pathlib
import re
import signal
import subprocess
import threading
import time
import traceback
import urllib.error
import urllib.request

ROOT = pathlib.Path(__file__).resolve().parents[2]
CONTEXT = "gpu-aware-inference-scheduler"
PLATFORM = CONTEXT
TAG = "day13"


def utc():
    return datetime.datetime.now(datetime.timezone.utc).isoformat()


def ready_pods(items, workload=None):
    return [p for p in items if not p["metadata"].get("deletionTimestamp")
            and (workload is None or p["metadata"].get("annotations", {}).get("ai.dhiraj.io/workload-name") == workload)
            and any(c["type"] == "Ready" and c["status"] == "True" for c in p.get("status", {}).get("conditions", []))]


def eligible_uids(slices):
    return {e.get("targetRef", {}).get("uid") for s in slices for e in s.get("endpoints", [])
            if e.get("conditions", {}).get("ready") is True and not e.get("conditions", {}).get("terminating", False)}


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


class Live:
    def __init__(self, output):
        self.out = pathlib.Path(output).resolve()
        self.out.mkdir(parents=True, exist_ok=False)
        self.ns = "inference-it-" + str(int(time.time()))
        self.steps = []
        self.processes = []
        self.files = []
        self.orig_values = None
        self.platform_changed = False
        self.namespace_uid = None
        self.role_subjects = None
        self.http = urllib.request.build_opener(urllib.request.ProxyHandler({}), NoRedirect())
        self.log_lock = threading.Lock()
        self.trace_lock = threading.Lock()
        self.command_log = (self.out / "commands.log").open("w")
        self.trace_file = (self.out / "requests.csv").open("w", newline="")
        self.trace = csv.DictWriter(self.trace_file, fieldnames=["scenario", "started_at", "finished_at", "latency_ms", "http_status", "backend", "policy", "error", "prompt_bytes"])
        self.trace.writeheader()

    def save(self, name, value):
        (self.out / name).write_text(json.dumps(value, indent=2) + "\n")

    def command(self, args, data=None, timeout=200, check=True):
        payload = json.dumps(data) if data is not None else None
        result = subprocess.run(args, input=payload, text=True, capture_output=True, cwd=ROOT, timeout=timeout)
        with self.log_lock:
            self.command_log.write(utc() + " " + json.dumps(args) + "\n" + result.stdout + result.stderr + "\n")
            self.command_log.flush()
        if check and result.returncode:
            raise RuntimeError("command failed: " + repr(args) + "\n" + result.stdout + result.stderr)
        return result

    def k(self, *args, data=None, check=True):
        return self.command(["kubectl", "--context", CONTEXT, "--request-timeout=20s", *args], data=data, check=check)

    def h(self, *args, check=True):
        return self.command(["helm", "--kube-context", CONTEXT, *args], check=check)

    def get(self, kind, name=None, namespace=None):
        args = ["get", kind]
        if name: args.append(name)
        args.extend(["-o", "json"])
        if namespace: args.extend(["-n", namespace])
        return json.loads(self.k(*args).stdout)

    def wait(self, description, predicate, seconds=180):
        deadline = time.monotonic() + seconds
        last = None
        while time.monotonic() < deadline:
            try:
                value = predicate()
                if value: return value
            except (RuntimeError, OSError, KeyError) as error:
                last = str(error)
            time.sleep(.25)
        raise AssertionError("timeout: " + description + ": " + str(last))

    def passed(self, name, details):
        self.steps.append({"name": name, "passed": True, "at": utc(), "details": details})
        self.save("progress.json", self.steps)
        print("PASS:", name, json.dumps(details), flush=True)

    def stream(self, name, args):
        file = (self.out / name).open("w")
        self.files.append(file)
        p = subprocess.Popen(args, stdout=file, stderr=subprocess.STDOUT, cwd=ROOT)
        self.processes.append(p)
        return p

    def proxy(self):
        self.stream("proxy.log", ["kubectl", "--context", CONTEXT, "proxy", "--address=127.0.0.1", "--port=0"])
        def address():
            match = re.search(r"Starting to serve on 127\.0\.0\.1:(\d+)", (self.out / "proxy.log").read_text())
            return "http://127.0.0.1:" + match.group(1) if match else None
        self.base = self.wait("kubectl proxy", address, 20)

    def pod_url(self, pod):
        return self.base + "/api/v1/namespaces/" + self.ns + "/pods/" + pod + ":8080/proxy"

    def service_url(self):
        return self.base + "/api/v1/namespaces/" + self.ns + "/services/gateway-live:8080/proxy"

    def http_request(self, url, prompt=None, timeout=15, scenario=None):
        start = utc(); tick = time.monotonic()
        body = None if prompt is None else json.dumps({"prompt": prompt}, separators=(",", ":")).encode()
        request = urllib.request.Request(url, data=body, headers={"Content-Type": "application/json"})
        result = {"http_status": 0, "backend": "", "policy": "", "error": "", "body": None}
        try:
            try: response = self.http.open(request, timeout=timeout)
            except urllib.error.HTTPError as error: response = error
            with response:
                result.update(http_status=response.code, backend=response.headers.get("X-Inference-Backend", ""), policy=response.headers.get("X-Routing-Policy", ""))
                data = response.read(131073)
                assert len(data) <= 131072, "response too large"
                result["body"] = json.loads(data)
        except Exception as error:
            result["error"] = str(error)
        result.update(started_at=start, finished_at=utc(), latency_ms=(time.monotonic() - tick) * 1000)
        if scenario:
            with self.trace_lock:
                self.trace.writerow({**{k: result[k] for k in ["started_at", "finished_at", "latency_ms", "http_status", "backend", "policy", "error"]}, "scenario": scenario, "prompt_bytes": len(prompt.encode()) if prompt else 0})
                self.trace_file.flush()
        return result

    def gateway_pod(self):
        pods = self.get("pods", namespace=self.ns)["items"]
        matches = [p for p in ready_pods(pods) if p["metadata"].get("labels", {}).get("app.kubernetes.io/name") == "inference-gateway"]
        return matches[0] if len(matches) == 1 else None

    def backend(self, name):
        w = self.get("aiworkload", name, self.ns)
        pods = ready_pods(self.get("pods", namespace=self.ns)["items"], name)
        if w.get("status", {}).get("observedGeneration") != w["metadata"]["generation"] or w.get("status", {}).get("readyReplicas") != 1 or len(pods) != 1:
            return None
        return pods[0]

    def endpoints(self):
        return [s for s in self.get("endpointslices", namespace=self.ns)["items"]
                if s["metadata"].get("labels", {}).get("kubernetes.io/service-name") == "live-pool"]

    def label_backends(self):
        result = []
        for name in ["live-fast", "live-slow"]:
            pod = self.wait("ready " + name, lambda: self.backend(name))
            self.k("label", "pod", pod["metadata"]["name"], "ai.dhiraj.io/integration-pool=mock", "--overwrite", "-n", self.ns)
            result.append(pod)
        want = {p["metadata"]["uid"] for p in result}
        self.wait("pool EndpointSlice UIDs", lambda: want.issubset(eligible_uids(self.endpoints())))
        self.save("pool-current-pods.json", result)
        return result

    def stats(self):
        return [self.http_request(self.pod_url(p["metadata"]["name"]) + "/stats")["body"] for p in self.label_cache]

    def preflight(self):
        self.command(["bash", "-c", 'source "$1/scripts/lib/environment.sh"; topology', "gateway-live", str(ROOT)])
        nodes = self.get("nodes")["items"]
        self.gpu = next(n["metadata"]["name"] for n in nodes if n["metadata"]["labels"].get("ai.dhiraj.io/gpu-node") == "true")
        self.cpu = next(n["metadata"]["name"] for n in nodes if n["metadata"]["labels"].get("ai.dhiraj.io/cpu-node") == "true")
        self.save("nodes-before.json", nodes)
        self.save("pods-before.json", self.k("get", "pods", "-A", "-o", "json").stdout)
        original = self.h("get", "values", PLATFORM, "-n", "ai-system", "--all", "-o", "json")
        self.orig_values = json.loads(original.stdout)
        self.save("platform-original-values.json", self.orig_values)
        self.passed("owned cluster preflight", {"gpu_node": self.gpu, "cpu_node": self.cpu, "namespace": self.ns})

    def deploy(self):
        values = copy.deepcopy(self.orig_values)
        pods = json.loads(self.k("get", "pods", "-A", "-o", "json").stdout)["items"]
        used = sum(int(c.get("resources", {}).get("requests", {}).get("ai.dhiraj.io/gpu", "0"))
                   for p in pods if p.get("status", {}).get("phase") not in ("Succeeded", "Failed")
                   for c in p["spec"]["containers"])
        devices = max(int(values["plugin"]["devices"]), used + 2)
        assert devices <= 256
        for section, component in [("operator", "operator"), ("plugin", "fake-device-plugin")]:
            values[section]["image"] = "gpu-aware-inference-scheduler/" + component + ":" + TAG
            values[section]["imageID"] = self.command(["docker", "--context", "colima-" + CONTEXT, "image", "inspect", values[section]["image"], "--format", "{{.Id}}"], timeout=30).stdout.strip()
        values["plugin"]["devices"] = devices
        self.save("platform-test-values.json", values)
        self.platform_changed = True
        self.h("upgrade", PLATFORM, "charts/gpu-node-selector", "-n", "ai-system", "--reset-values", "-f", str(self.out / "platform-test-values.json"), "--wait", "--timeout", "180s")
        self.wait("expanded fake devices", lambda: int(self.get("node", self.gpu)["status"]["allocatable"].get("ai.dhiraj.io/gpu", "0")) == devices)
        self.k("create", "-f", "-", data={"apiVersion": "v1", "kind": "Namespace", "metadata": {"name": self.ns, "labels": {"ai.dhiraj.io/integration-run": self.ns}}})
        self.namespace_uid = self.get("namespace", self.ns)["metadata"]["uid"]
        self.backend_values = {}
        for name, capacity, base in [("live-fast", 4, 30), ("live-slow", 1, 150)]:
            settings = {"name": name, "image": "gpu-aware-inference-scheduler/mock-inference:" + TAG, "replicas": 1,
                        "simulation": {"concurrency": capacity, "queueCapacity": 16, "baseDelayMs": base, "workUnitDelayMs": 2, "maxWorkUnits": 256}}
            self.backend_values[name] = settings
            self.upgrade_backend(name, settings)
        self.proxy()
        self.k("create", "-f", "-", data={"apiVersion": "v1", "kind": "Service", "metadata": {"name": "live-pool", "namespace": self.ns},
               "spec": {"selector": {"ai.dhiraj.io/integration-pool": "mock"}, "ports": [{"name": "http", "port": 8080, "targetPort": "http"}]}})
        self.label_cache = self.label_backends()
        self.stream("endpoints-watch.jsonl", ["kubectl", "--context", CONTEXT, "get", "endpointslices", "-n", self.ns, "--watch", "--output-watch-events", "-o", "json"])
        self.gateway_values = {"image": "gpu-aware-inference-scheduler/inference-gateway:" + TAG, "backend": {"service": "live-pool"}, "routing": {"policy": "round_robin"}}
        self.upgrade_gateway("round_robin")
        samples = self.stats()
        assert all(s and s["ready"] and s["devices"] for s in samples)
        assert [s["capacity"] for s in samples] == [4, 1]
        devices = [set(s["devices"].split(",")) for s in samples]
        assert devices[0].isdisjoint(devices[1])
        for pod in self.label_cache:
            assert pod["spec"]["nodeName"] == self.gpu
            assert pod["spec"]["containers"][0]["resources"]["requests"]["ai.dhiraj.io/gpu"] == "1"
        self.save("unequal-backend-stats.json", samples)
        self.save("pool-settings.json", self.backend_values)
        self.passed("live operator placement, device allocation and heterogeneous pool", {"pod_uids": [p["metadata"]["uid"] for p in self.label_cache], "capacities": [4, 1], "devices": [sorted(d) for d in devices]})

    def upgrade_backend(self, name, values):
        path = self.out / (name + "-values.json")
        path.write_text(json.dumps(values, indent=2) + "\n")
        self.h("upgrade", "--install", name, "charts/aiworkloads", "-n", self.ns, "-f", str(path), "--wait", "--timeout", "180s")
        self.wait("backend generation " + name, lambda: self.backend(name))

    def upgrade_gateway(self, policy):
        before = self.gateway_pod()
        self.gateway_values["routing"]["policy"] = policy
        self.save("gateway-" + policy + "-values.json", self.gateway_values)
        self.h("upgrade", "--install", "live", "charts/inference-gateway", "-n", self.ns, "-f", str(self.out / ("gateway-" + policy + "-values.json")), "--wait", "--timeout", "180s")
        pod = self.wait("gateway ready", self.gateway_pod)
        deployment = self.get("deployment", "gateway-live", self.ns)
        assert deployment["spec"]["strategy"]["type"] == "Recreate"
        assert "--policy=" + policy in pod["spec"]["containers"][0]["args"]
        assert pod["spec"]["nodeName"] == self.cpu
        if before and "--policy=" + policy not in before["spec"]["containers"][0]["args"]:
            assert before["metadata"]["uid"] != pod["metadata"]["uid"], "Policy changed without replacing the gateway pod"
        self.save("gateway-" + policy + "-pod.json", pod)
        return pod

    def policies(self):
        for policy in ["round_robin", "least_queue", "weighted"]:
            pod = self.upgrade_gateway(policy)
            directory = self.out / ("load-" + policy)
            result = self.command([str(ROOT / "bin/inference-load"), "-url", self.service_url() + "/inference", "-policy", policy,
                     "-environment", "kubernetes", "-scenario", "live-unequal", "-requests", "36", "-concurrency", "4", "-rate", "12",
                     "-warmup", "4", "-warmup-pause", "1s", "-backend-config", str(self.out / "pool-settings.json"), "-output", str(directory)])
            report = json.loads(result.stdout)
            assert report["valid_for_comparison"] and report["measured"]["successful"] == 36
            expected = {self.ns + "/" + p["metadata"]["name"] + "/" + p["metadata"]["uid"] + "@" + p["status"]["podIP"] + ":8080" for p in self.label_cache}
            assert set(report["measured"]["backend_counts"]).issubset(expected)
            self.passed("Helm rollout and " + policy, {"gateway_uid": pod["metadata"]["uid"], "successful": 36, "backends": report["measured"]["backend_counts"]})

    def stale_discovery(self):
        pod = self.gateway_pod(); url = self.pod_url(pod["metadata"]["name"])
        binding = self.get("rolebinding", "gateway-live", self.ns)
        self.role_subjects = binding["subjects"]
        self.k("patch", "rolebinding", "gateway-live", "-n", self.ns, "--type=merge", "-p", json.dumps({"subjects": []}))
        started = time.monotonic()
        try:
            self.wait("discovery expiry", lambda: self.http_request(url + "/readyz")["http_status"] == 503, 12)
            elapsed = time.monotonic() - started
            stale = self.http_request(url + "/inference", "expired discovery", scenario="discovery_expired")
            assert stale["http_status"] == 503 and not stale["backend"]
            assert all(s and s["ready"] for s in self.stats())
            self.save("discovery-outage-logs.json", self.k("logs", pod["metadata"]["name"], "-n", self.ns, "--timestamps").stdout)
            assert elapsed < 12
        finally:
            self.k("patch", "rolebinding", "gateway-live", "-n", self.ns, "--type=merge", "-p", json.dumps({"subjects": self.role_subjects}))
            self.role_subjects = None
        self.wait("discovery recovery", lambda: self.http_request(url + "/readyz")["http_status"] == 200, 15)
        assert self.http_request(url + "/inference", "recovered discovery", scenario="discovery_recovered")["http_status"] == 200
        allowed = self.k("auth", "can-i", "list", "endpointslices", "-n", self.ns, "--as", "system:serviceaccount:" + self.ns + ":gateway-live").stdout.strip()
        denied = self.k("auth", "can-i", "list", "endpointslices", "-n", "ai-workloads", "--as", "system:serviceaccount:" + self.ns + ":gateway-live", check=False).stdout.strip()
        assert allowed == "yes" and denied == "no"
        self.passed("live discovery outage, expiry, recovery and namespace RBAC", {"expiry_observed_seconds": elapsed, "same_namespace": allowed, "other_namespace": denied})

    def churn(self):
        self.upgrade_gateway("round_robin")
        old = self.backend("live-slow")
        done = threading.Event(); traffic = []
        def background():
            while not done.is_set():
                traffic.append(self.http_request(self.service_url() + "/inference", "churn", scenario="pod_churn"))
                done.wait(.15)
        thread = threading.Thread(target=background); thread.start()
        try:
            self.k("delete", "pod", old["metadata"]["name"], "-n", self.ns, "--wait=false")
            self.wait("old endpoint removed/unready", lambda: old["metadata"]["uid"] not in eligible_uids(self.endpoints()), 20)
            self.save("endpoints-old-ineligible.json", self.endpoints())
            new = self.wait("replacement pod", lambda: (lambda p: p if p and p["metadata"]["uid"] != old["metadata"]["uid"] else None)(self.backend("live-slow")))
            self.label_cache = self.label_backends()
            def selected_new():
                result = self.http_request(self.service_url() + "/inference", "replacement", scenario="replacement")
                return result if result["http_status"] == 200 and "/" + new["metadata"]["uid"] + "@" in result["backend"] else None
            response = self.wait("new pod selected", selected_new, 15)
        finally:
            done.set(); thread.join(20); assert not thread.is_alive()
        assert any(r["http_status"] == 200 for r in traffic)
        self.save("pod-churn-traffic.json", traffic)
        self.passed("live pod deletion and EndpointSlice replacement under traffic", {"old_uid": old["metadata"]["uid"], "new_uid": new["metadata"]["uid"], "new_backend_header": response["backend"], "traffic_attempts": len(traffic)})

    def saturation(self):
        for name in self.backend_values:
            settings = copy.deepcopy(self.backend_values[name])
            settings["simulation"].update(concurrency=1, queueCapacity=3, baseDelayMs=1000, workUnitDelayMs=20)
            self.upgrade_backend(name, settings)
        self.label_cache = self.label_backends()
        self.wait("fresh gateway after backend replacement", lambda: self.http_request(self.service_url() + "/readyz")["http_status"] == 200)
        # The maximum valid prompt takes 6.12s. With two active slots and queued
        # requests, the default 10s gateway deadline cancels the second pair.
        prompt = "x" * 65523
        with concurrent.futures.ThreadPoolExecutor(max_workers=4) as workers:
            futures = [workers.submit(self.http_request, self.service_url() + "/inference", prompt, 18, "gateway_timeout") for _ in range(4)]
            self.wait("active and queued backend work", lambda: sum(s["active_requests"] for s in self.stats()) == 2 and sum(s["queued_requests"] for s in self.stats()) >= 2, 5)
            burst = []
            with concurrent.futures.ThreadPoolExecutor(max_workers=8) as clients:
                burst = list(clients.map(lambda _: self.http_request(self.service_url() + "/inference", "burst", scenario="overload"), range(24)))
            assert any(r["http_status"] in (429, 503) for r in burst)
            assert self.http_request(self.service_url() + "/readyz")["http_status"] == 200
            responses = [f.result() for f in futures]
        assert sum(r["http_status"] == 200 for r in responses) == 2
        assert sum(r["http_status"] == 504 for r in responses) == 2
        self.wait("gateway timeout released backend work", lambda: all(s["active_requests"] == s["queued_requests"] == 0 for s in self.stats()), 5)
        cancellation = self.http_request(self.service_url() + "/inference", prompt, .3, "client_cancel")
        assert cancellation["error"]
        self.wait("client cancellation propagated", lambda: all(s["active_requests"] == s["queued_requests"] == 0 for s in self.stats()), 5)
        time.sleep(1)
        assert self.http_request(self.service_url() + "/inference", "capacity recovered", scenario="capacity_recovered")["http_status"] == 200
        self.passed("live overload, gateway deadline and client cancellation", {"burst_statuses": {str(code): sum(r["http_status"] == code for r in burst) for code in {r["http_status"] for r in burst}}, "long_statuses": [r["http_status"] for r in responses], "client_cancel": cancellation["error"]})

    def shutdown(self):
        pod = self.gateway_pod(); name = pod["metadata"]["name"]
        container = pod["status"]["containerStatuses"][0]
        container_id = container["containerID"].split("://", 1)[1]
        assert re.fullmatch("[a-f0-9]{64}", container_id)
        self.stream("gateway-shutdown-follow.log", ["kubectl", "--context", CONTEXT, "logs", name, "-n", self.ns, "--timestamps", "--follow"])
        with concurrent.futures.ThreadPoolExecutor(max_workers=1) as workers:
            future = workers.submit(self.http_request, self.pod_url(name) + "/inference", "x" * 65523, 18, "gateway_shutdown")
            self.wait("active request before gateway SIGTERM", lambda: sum(s["active_requests"] for s in self.stats()) == 1, 4)
            started = utc()
            self.command(["minikube", "--profile", CONTEXT, "ssh", "--node", self.cpu, "--", "sudo", "crictl", "stop", "--timeout", "20", container_id], timeout=40)
            response = future.result()
        assert response["http_status"] == 200 and not response["error"]
        self.wait("gateway container restart", lambda: (lambda p: p if p and p["status"]["containerStatuses"][0]["restartCount"] > container["restartCount"] else None)(self.gateway_pod()), 90)
        previous = self.k("logs", name, "-n", self.ns, "--previous", "--timestamps").stdout
        assert "gateway shutdown: admission stopped; draining active requests" in previous
        assert "gateway shutdown: active requests drained" in previous
        stopping = next(line.split(" ", 1)[0] for line in previous.splitlines() if "gateway shutdown: admission stopped" in line)
        assert stopping < response["finished_at"].replace("+00:00", "Z")
        self.save("gateway-shutdown-previous-logs.json", previous)
        assert self.http_request(self.service_url() + "/inference", "restarted gateway", scenario="gateway_restarted")["http_status"] == 200
        self.passed("SIGTERM drains an active request and kubelet restarts gateway", {"container_id": container_id, "stop_command_at": started, "admission_stopped_at": stopping, "client_finished_at": response["finished_at"], "http_status": response["http_status"]})

    def cleanup(self):
        errors = []
        if self.namespace_uid:
            try:
                current = self.get("namespace", self.ns)
                assert current["metadata"]["uid"] == self.namespace_uid and current["metadata"]["labels"].get("ai.dhiraj.io/integration-run") == self.ns, "Namespace ownership changed; refusing deletion"
                if self.role_subjects:
                    self.k("patch", "rolebinding", "gateway-live", "-n", self.ns, "--type=merge", "-p", json.dumps({"subjects": self.role_subjects}))
                self.k("delete", "namespace", self.ns, "--wait=true", "--timeout=120s")
            except Exception as error: errors.append(str(error))
        if self.platform_changed:
            try:
                # Restore the original complete Helm values, including image IDs
                # and device count, only after test consumers have disappeared.
                assert not self.k("get", "namespace", self.ns, "--ignore-not-found", "-o", "name").stdout.strip(), "Test namespace still exists; refusing to shrink GPU capacity"
                self.h("upgrade", PLATFORM, "charts/gpu-node-selector", "-n", "ai-system", "--reset-values", "-f", str(self.out / "platform-original-values.json"), "--wait", "--timeout", "180s")
                restored = json.loads(self.h("get", "values", PLATFORM, "-n", "ai-system", "--all", "-o", "json").stdout)
                assert restored == self.orig_values
                count = int(self.orig_values["plugin"]["devices"])
                self.wait("original fake device capacity restored", lambda: int(self.get("node", self.gpu)["status"]["allocatable"].get("ai.dhiraj.io/gpu", "0")) == count)
            except Exception as error: errors.append(str(error))
        for p in self.processes:
            if p.poll() is None:
                p.terminate()
                try: p.wait(timeout=5)
                except subprocess.TimeoutExpired: p.kill(); p.wait()
        for file in self.files: file.close()
        self.save("cleanup.json", {"passed": not errors, "errors": errors, "namespace": self.ns, "original_platform_restored": self.platform_changed and not errors})
        self.trace_file.close(); self.command_log.close()
        return errors

    def execute(self):
        error = None
        try:
            self.preflight(); self.deploy(); self.policies(); self.stale_discovery(); self.churn(); self.saturation(); self.shutdown()
            self.save("pods-final.json", self.get("pods", namespace=self.ns))
            self.save("endpoints-final.json", self.endpoints())
        except BaseException as caught:
            error = repr(caught)
            (self.out / "failure-traceback.txt").write_text(traceback.format_exc())
            print("FAIL:", error, flush=True)
            try:
                self.save("failure-pods.json", self.get("pods", namespace=self.ns))
                self.save("failure-events.json", self.get("events", namespace=self.ns))
            except Exception: pass
        finally:
            errors = self.cleanup()
            self.save("result.json", {"passed": error is None and not errors, "error": error, "cleanup_errors": errors, "namespace": self.ns, "checks": self.steps, "environment": "Kubernetes with CPU-only mock inference"})
        return 0 if error is None and not errors else 1


def main():
    def interrupted(*_):
        raise KeyboardInterrupt("integration interrupted")
    signal.signal(signal.SIGTERM, interrupted)
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--output", required=True)
    args = parser.parse_args()
    # Direct invocation has the same guard as the Make/shell entry point.
    subprocess.run(["bash", "-c", 'source "$1/scripts/lib/environment.sh"; topology', "gateway-live", str(ROOT)], cwd=ROOT, check=True)
    return Live(args.output).execute()


if __name__ == "__main__":
    raise SystemExit(main())
