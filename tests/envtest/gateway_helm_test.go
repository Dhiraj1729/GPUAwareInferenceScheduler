//go:build envtest

package envtest_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
)

func TestGatewayHelmPolicyUpgrade(t *testing.T) {
	// This creates only a temporary loopback API server, not a project cluster.
	environment := &envtest.Environment{}
	cfg, err := environment.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := environment.Stop(); err != nil {
			t.Error(err)
		}
	})
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := appsv1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	c, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	namespace := "gateway-helm-test"
	if err := c.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: namespace}}); err != nil {
		t.Fatal(err)
	}
	backend := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "mock-llama", Namespace: namespace}, Spec: corev1.ServiceSpec{Ports: []corev1.ServicePort{{Port: 8080}}}}
	if err := c.Create(ctx, backend); err != nil {
		t.Fatal(err)
	}
	before := backend.DeepCopy()
	directory := t.TempDir()
	configPath := filepath.Join(directory, "envtest-kubeconfig")
	local := clientcmdapi.Config{Clusters: map[string]*clientcmdapi.Cluster{"envtest": {Server: cfg.Host, CertificateAuthorityData: cfg.CAData}}, AuthInfos: map[string]*clientcmdapi.AuthInfo{"envtest": {ClientCertificateData: cfg.CertData, ClientKeyData: cfg.KeyData}}, Contexts: map[string]*clientcmdapi.Context{"envtest": {Cluster: "envtest", AuthInfo: "envtest"}}, CurrentContext: "envtest"}
	if err := clientcmd.WriteToFile(local, configPath); err != nil {
		t.Fatal(err)
	}
	helmenv := []string{}
	for _, value := range os.Environ() {
		if !strings.HasPrefix(value, "HELM_") {
			helmenv = append(helmenv, value)
		}
	}
	helmenv = append(helmenv, "HELM_CACHE_HOME="+filepath.Join(directory, "cache"), "HELM_CONFIG_HOME="+filepath.Join(directory, "config"), "HELM_DATA_HOME="+filepath.Join(directory, "data"))
	helms := func(args ...string) {
		t.Helper()
		flags := append([]string{"--kubeconfig", configPath, "--kube-context", "envtest", "--namespace", namespace}, args...)
		command := exec.CommandContext(ctx, "helm", flags...)
		command.Env = helmenv
		if output, err := command.CombinedOutput(); err != nil {
			t.Fatalf("Helm against local envtest: %v\n%s", err, output)
		}
	}
	var generation int64
	for i, policy := range []string{"round_robin", "least_queue", "weighted"} {
		args := []string{"upgrade", "--install", "inference", "../../charts/inference-gateway", "--timeout", "30s", "--set", "routing.policy=" + policy}
		if i > 0 {
			args = append(args, "--reuse-values")
		}
		// No --wait: envtest intentionally has no Deployment controller or pods.
		helms(args...)
		deployment := &appsv1.Deployment{}
		if err := c.Get(ctx, client.ObjectKey{Namespace: namespace, Name: "gateway-inference"}, deployment); err != nil {
			t.Fatal(err)
		}
		if deployment.Generation <= generation || deployment.Spec.Template.Spec.Containers[0].Args[2] != "--policy="+policy || *deployment.Spec.Replicas != 1 || deployment.Spec.Strategy.Type != appsv1.RecreateDeploymentStrategyType {
			t.Fatalf("Helm policy update did not change desired gateway: %+v", deployment.Spec)
		}
		if deployment.Annotations["meta.helm.sh/release-name"] != "inference" || len(deployment.OwnerReferences) != 0 {
			t.Fatal("gateway ownership drift")
		}
		generation = deployment.Generation
	}
	helms("uninstall", "inference", "--timeout", "30s")
	for _, object := range []client.Object{&appsv1.Deployment{}, &corev1.Service{}, &corev1.ServiceAccount{}} {
		if err := c.Get(ctx, client.ObjectKey{Namespace: namespace, Name: "gateway-inference"}, object); !apierrors.IsNotFound(err) {
			t.Fatalf("Helm gateway cleanup incomplete: %T %v", object, err)
		}
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(backend), backend); err != nil {
		t.Fatal(err)
	}
	if backend.UID != before.UID || !reflect.DeepEqual(backend.Spec, before.Spec) {
		t.Fatal("gateway release changed/deleted backend Service")
	}
}
