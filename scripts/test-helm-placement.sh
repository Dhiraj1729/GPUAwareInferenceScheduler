#!/usr/bin/env bash
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd -P)"
python3 - "$root/scripts/lib/workload-placement.jq" <<'PY'
import copy, json, subprocess, sys
pod = {"metadata":{"annotations":{"ai.dhiraj.io/workload-name":"mock"}},
       "status":{"phase":"Running","conditions":[{"type":"Ready","status":"True"}]},
       "spec":{"nodeName":"gpu-worker","nodeSelector":{"ai.dhiraj.io/gpu-node":"true","ai.dhiraj.io/gpu-product":"A100"},
               "containers":[{"resources":{"requests":{"ai.dhiraj.io/gpu":"1"},"limits":{"ai.dhiraj.io/gpu":"1"}}}],
               "tolerations":[{"key":"ai.dhiraj.io/gpu","operator":"Equal","value":"true","effect":"NoSchedule"}]}}
cmd = ["jq","-e","--arg","name","mock","--arg","gpu","gpu-worker","--argjson","n","2","--arg","count","1","--arg","product","A100","-f",sys.argv[1]]
def check(items, expected):
    result = subprocess.run(cmd,input=json.dumps({"items":items}),text=True,capture_output=True)
    assert (result.returncode==0)==expected, (items,result.stdout,result.stderr)
current = [copy.deepcopy(pod),copy.deepcopy(pod)]
history = []
for phase in ["Failed","Succeeded"]:
    old = copy.deepcopy(pod); old["status"]["phase"]=phase; old["spec"]["nodeName"]="old-node"; history.append(old)
check(current+history,True)
pending = copy.deepcopy(pod);pending["status"]={"phase":"Pending"};check(current+[pending],False)
current[0]["status"]["conditions"][0]["status"]="False";check(current+history,False)
print("PASS: Helm placement ignores terminal history and rejects extra/unready current replicas.")
PY
