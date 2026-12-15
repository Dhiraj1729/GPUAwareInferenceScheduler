package helm_test

import (
	"encoding/json"
	"os/exec"
	"reflect"
	"strings"
	"testing"

	"github.com/Dhiraj1729/GpuNodeSelector/internal/gateway"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
)

func gatewayObjects(t *testing.T, release string, args ...string) map[string][]byte {
	t.Helper()
	cmd := append([]string{"template", release, "../../charts/inference-gateway", "--namespace", "ai-workloads"}, args...)
	out, err := exec.Command("helm", cmd...).CombinedOutput()
	if err != nil {
		t.Fatalf("gateway chart: %v\n%s", err, out)
	}
	return objects(t, out)
}

func TestGatewayOwnershipSecurityAndDiscoveryRBAC(t *testing.T) {
	got := gatewayObjects(t, "inference")
	if len(got) != 5 {
		t.Fatalf("unexpected gateway objects: %v", got)
	}
	for _, kind := range []string{"Deployment", "Service", "ServiceAccount", "Role", "RoleBinding"} {
		var metadata struct {
			Metadata metav1.ObjectMeta `json:"metadata"`
		}
		if err := json.Unmarshal(got[kind], &metadata); err != nil {
			t.Fatal(err)
		}
		if metadata.Metadata.Name != "gateway-inference" || metadata.Metadata.Namespace != "ai-workloads" || len(metadata.Metadata.OwnerReferences) != 0 || metadata.Metadata.Labels["app.kubernetes.io/managed-by"] != "Helm" || metadata.Metadata.Labels["app.kubernetes.io/part-of"] != "gpu-aware-inference-scheduler" {
			t.Fatalf("gateway metadata/ownership: %+v", metadata.Metadata)
		}
	}
	var d appsv1.Deployment
	var s corev1.Service
	var sa corev1.ServiceAccount
	var role rbacv1.Role
	var binding rbacv1.RoleBinding
	for _, item := range []struct {
		kind  string
		value any
	}{{"Deployment", &d}, {"Service", &s}, {"ServiceAccount", &sa}, {"Role", &role}, {"RoleBinding", &binding}} {
		if err := json.Unmarshal(got[item.kind], item.value); err != nil {
			t.Fatal(err)
		}
	}
	if *d.Spec.Replicas != 1 || d.Spec.Strategy.Type != appsv1.RecreateDeploymentStrategyType || d.Spec.Strategy.RollingUpdate != nil {
		t.Fatal("gateway could overlap independent ledgers")
	}
	p := d.Spec.Template.Spec
	c := p.Containers[0]
	if len(p.Containers) != 1 || p.ServiceAccountName != sa.Name || p.AutomountServiceAccountToken == nil || !*p.AutomountServiceAccountToken || sa.AutomountServiceAccountToken == nil || !*sa.AutomountServiceAccountToken {
		t.Fatal("in-cluster discovery authentication missing")
	}
	if p.SecurityContext == nil || !*p.SecurityContext.RunAsNonRoot || *p.SecurityContext.RunAsUser != 65532 || *p.SecurityContext.RunAsGroup != 65532 || p.SecurityContext.SeccompProfile.Type != corev1.SeccompProfileTypeRuntimeDefault || !*c.SecurityContext.ReadOnlyRootFilesystem || *c.SecurityContext.AllowPrivilegeEscalation || !reflect.DeepEqual(c.SecurityContext.Capabilities.Drop, []corev1.Capability{"ALL"}) {
		t.Fatal("gateway security contract violated")
	}
	if p.HostNetwork || p.HostPID || p.HostIPC || len(p.Volumes) > 0 || len(p.Tolerations) > 0 || p.NodeSelector["ai.dhiraj.io/cpu-node"] != "true" || *p.TerminationGracePeriodSeconds != 20 {
		t.Fatal("unexpected host/GPU access, placement or drain grace")
	}
	if len(c.Resources.Requests) != 2 || len(c.Resources.Limits) != 1 || c.Resources.Requests.Cpu().String() != "100m" || c.Resources.Requests.Memory().String() != "128Mi" || c.Resources.Limits.Memory().String() != "256Mi" {
		t.Fatal("gateway invented GPU resources or lost resource bounds")
	}
	if c.Image != "gpu-aware-inference-scheduler/inference-gateway:dev" || c.ImagePullPolicy != corev1.PullIfNotPresent || c.Ports[0].ContainerPort != 8080 || c.LivenessProbe.HTTPGet.Path != "/healthz" || c.ReadinessProbe.HTTPGet.Path != "/readyz" || c.ReadinessProbe.HTTPGet.Port.StrVal != "http" {
		t.Fatal("gateway image/probe/port contract")
	}
	if !reflect.DeepEqual(s.Spec.Selector, d.Spec.Selector.MatchLabels) || !reflect.DeepEqual(s.Spec.Selector, d.Spec.Template.Labels) || s.Spec.Type != corev1.ServiceTypeClusterIP || s.Spec.Ports[0].TargetPort.StrVal != "http" {
		t.Fatal("gateway Service does not select only its gateway")
	}
	if !reflect.DeepEqual(role.Rules, []rbacv1.PolicyRule{{APIGroups: []string{"discovery.k8s.io"}, Resources: []string{"endpointslices"}, Verbs: []string{"list"}}}) || binding.RoleRef.Kind != "Role" || binding.RoleRef.Name != role.Name || len(binding.Subjects) != 1 || binding.Subjects[0].Name != sa.Name || binding.Subjects[0].Namespace != sa.Namespace {
		t.Fatal("gateway discovery RBAC exceeds namespace-scoped listing")
	}
}

func TestGatewayPolicyChangesPodTemplateOnly(t *testing.T) {
	base := gatewayObjects(t, "inference")
	var previous appsv1.Deployment
	if err := json.Unmarshal(base["Deployment"], &previous); err != nil {
		t.Fatal(err)
	}
	for _, policy := range []string{gateway.RoundRobin, gateway.LeastQueue, gateway.Weighted} {
		got := gatewayObjects(t, "inference", "--set", "routing.policy="+policy)
		var d appsv1.Deployment
		if err := json.Unmarshal(got["Deployment"], &d); err != nil {
			t.Fatal(err)
		}
		wantArgs := []string{"--namespace=ai-workloads", "--backend-service=mock-llama", "--policy=" + policy, "--port=8080"}
		if !reflect.DeepEqual(d.Spec.Template.Spec.Containers[0].Args, wantArgs) {
			t.Fatalf("policy args: %v", d.Spec.Template.Spec.Containers[0].Args)
		}
		if err := (gateway.Config{Port: 8080, Namespace: "ai-workloads", BackendService: "mock-llama", Policy: policy}).Validate(); err != nil {
			t.Fatal(err)
		}
		want := previous.DeepCopy()
		want.Spec.Template.Spec.Containers[0].Args = wantArgs
		if !reflect.DeepEqual(want.Spec, d.Spec) {
			t.Fatal("policy upgrade changed more than pod arguments")
		}
		for _, kind := range []string{"Service", "Role", "RoleBinding", "ServiceAccount"} {
			if !reflect.DeepEqual(base[kind], got[kind]) {
				t.Fatalf("policy upgrade altered %s", kind)
			}
		}
	}
	changed := gatewayObjects(t, "inference", "--set-string", "imageID=sha256:rebuilt", "--set", "service.port=9090,backend.service=another-model")
	var d appsv1.Deployment
	var s corev1.Service
	_ = json.Unmarshal(changed["Deployment"], &d)
	_ = json.Unmarshal(changed["Service"], &s)
	if d.Spec.Template.Annotations["ai.dhiraj.io/image-id"] != "sha256:rebuilt" || s.Spec.Ports[0].Port != 9090 || d.Spec.Template.Spec.Containers[0].Args[1] != "--backend-service=another-model" {
		t.Fatal("useful gateway configuration ignored")
	}
	other := gatewayObjects(t, "other")
	if reflect.DeepEqual(base["Service"], other["Service"]) {
		t.Fatal("two gateway releases share identities")
	}
}

func TestGatewayInvalidValuesAndTemplateGuards(t *testing.T) {
	critical := []string{"routing.policy=unknown", "routing.policy=", "routing.policy=null", "routing.policy=true", "routing.policy=2", "routing.policy=ROUND_ROBIN", "routing=null", "replicaCount=0", "replicaCount=2", "replicaCount=1.5", "replicaCount=true", "replicaCount=null", "backend.service=bad/name", "backend.service=gateway-test"}
	for _, skip := range []bool{false, true} {
		for _, value := range critical {
			args := []string{"template", "test", "../../charts/inference-gateway", "--set", value}
			if skip {
				args = append(args, "--skip-schema-validation")
			}
			out, err := exec.Command("helm", args...).CombinedOutput()
			if err == nil {
				t.Fatalf("accepted %s (skip schema=%v): %s", value, skip, out)
			}
		}
	}
	for _, value := range []string{"service.port=0", "service.port=65536", "image=", "imagePullPolicy=bad", "routing.extra=true", "backend.namespace=foreign", "autoscaling.enabled=true"} {
		if out, err := exec.Command("helm", "template", "test", "../../charts/inference-gateway", "--set", value).CombinedOutput(); err == nil {
			t.Fatalf("accepted %s: %s", value, out)
		}
	}
	if _, err := exec.Command("helm", "template", "test", "../../charts/inference-gateway", "--skip-schema-validation", "--set-string", "replicaCount=1").CombinedOutput(); err == nil {
		t.Fatal("template guard accepted string replica count")
	}
	for _, policy := range []string{gateway.RoundRobin, gateway.LeastQueue, gateway.Weighted} {
		gatewayObjects(t, "inference", "--skip-schema-validation", "--set", "routing.policy="+policy)
	}
	long := strings.Repeat("a", 53)
	got := gatewayObjects(t, long)
	var s corev1.Service
	_ = json.Unmarshal(got["Service"], &s)
	if len(s.Name) > 63 {
		t.Fatal("valid Helm release overflows Service name")
	}
	numeric := gatewayObjects(t, "123")
	if err := json.Unmarshal(numeric["Service"], &s); err != nil {
		t.Fatal(err)
	}
	if s.Spec.Selector["app.kubernetes.io/instance"] != "123" {
		t.Fatal("numeric release label was not retained as a string")
	}
	dotted := gatewayObjects(t, "model.v1")
	var dottedService corev1.Service
	if err := json.Unmarshal(dotted["Service"], &dottedService); err != nil {
		t.Fatal(err)
	}
	if len(validation.IsDNS1035Label(dottedService.Name)) != 0 || dottedService.Name == "gateway-model-v1" {
		t.Fatal("dotted release did not get a distinct valid Service name")
	}
}
