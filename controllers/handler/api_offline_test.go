package handler

import (
	"strings"
	"testing"

	rainbondv1alpha1 "github.com/goodrain/rainbond-operator/api/v1alpha1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func offlineAPIForTest(t *testing.T) *api {
	t.Helper()
	t.Setenv("IS_SQLLITE", "true")
	for _, name := range []string{"OFFLINE_UPGRADE_ENABLED", "OFFLINE_UPGRADE_PVC", "OFFLINE_UPGRADE_STORAGE_CLASS", "OFFLINE_UPGRADE_STORAGE_REQUEST", "OFFLINE_UPGRADE_RUNNER_IMAGE", "OFFLINE_UPGRADE_REGISTRY"} {
		t.Setenv(name, "")
	}
	return &api{component: &rainbondv1alpha1.RbdComponent{ObjectMeta: metav1.ObjectMeta{Name: APIName, Namespace: "rbd-system"}}, cluster: &rainbondv1alpha1.RainbondCluster{}, labels: map[string]string{}}
}

func TestAPIOfflineStorageIsOptInAndPersistent(t *testing.T) {
	a := offlineAPIForTest(t)
	deployment := a.deployment().(*appsv1.Deployment)
	for _, v := range deployment.Spec.Template.Spec.Volumes {
		if v.Name == "offline-upgrades" {
			t.Fatal("offline storage changed an existing deployment without opt-in")
		}
	}
	for _, value := range deployment.Spec.Template.Spec.Containers[0].Env {
		if strings.HasPrefix(value.Name, "OFFLINE_UPGRADE_") {
			t.Fatal("offline update was enabled without opt-in")
		}
	}
	t.Setenv("OFFLINE_UPGRADE_ENABLED", "true")
	t.Setenv("OFFLINE_UPGRADE_STORAGE_CLASS", "offline-storage")
	t.Setenv("OFFLINE_UPGRADE_STORAGE_REQUEST", "80")
	deployment = a.deployment().(*appsv1.Deployment)
	found := false
	for _, v := range deployment.Spec.Template.Spec.Volumes {
		if v.Name == "offline-upgrades" && v.PersistentVolumeClaim != nil && v.PersistentVolumeClaim.ClaimName == "rbd-offline-packages" {
			found = true
		}
	}
	if !found {
		t.Fatal("enabled offline update has no persistent volume")
	}
	found = false
	for _, v := range a.ResourcesCreateIfNotExists() {
		if pvc, ok := v.(*corev1.PersistentVolumeClaim); ok && pvc.Name == "rbd-offline-packages" {
			found = true
			if pvc.Spec.StorageClassName == nil || *pvc.Spec.StorageClassName != "offline-storage" || len(pvc.Spec.AccessModes) != 1 || pvc.Spec.AccessModes[0] != corev1.ReadWriteOnce {
				t.Fatalf("incorrect offline volume specification: %+v", pvc.Spec)
			}
			size := pvc.Spec.Resources.Requests[corev1.ResourceStorage]
			if size.Value() != 80*1024*1024*1024 {
				t.Fatal("offline volume ignored configured capacity")
			}
		}
	}
	if !found {
		t.Fatal("enabled offline update does not provision its package volume")
	}
}

func TestAPIOfflineExistingClaimAndRunnerConfiguration(t *testing.T) {
	a := offlineAPIForTest(t)
	t.Setenv("OFFLINE_UPGRADE_ENABLED", "true")
	t.Setenv("OFFLINE_UPGRADE_PVC", "shared-offline-packages")
	runner := "registry.example/rbd-api@sha256:" + strings.Repeat("a", 64)
	t.Setenv("OFFLINE_UPGRADE_RUNNER_IMAGE", runner)
	t.Setenv("OFFLINE_UPGRADE_REGISTRY", "registry.example/internal")
	deployment := a.deployment().(*appsv1.Deployment)
	for _, v := range a.ResourcesCreateIfNotExists() {
		if _, ok := v.(*corev1.PersistentVolumeClaim); ok {
			t.Fatal("existing offline claim must not be recreated")
		}
	}
	for _, volume := range deployment.Spec.Template.Spec.Volumes {
		if volume.Name == "offline-upgrades" && volume.PersistentVolumeClaim.ClaimName != "shared-offline-packages" {
			t.Fatal("offline volume does not use configured existing claim")
		}
	}
	env := map[string]corev1.EnvVar{}
	for _, value := range deployment.Spec.Template.Spec.Containers[0].Env {
		env[value.Name] = value
	}
	for name, expected := range map[string]string{"OFFLINE_UPGRADE_ENABLED": "true", "OFFLINE_UPGRADE_ROOT": "/offline-upgrades", "OFFLINE_UPGRADE_PVC": "shared-offline-packages", "OFFLINE_UPGRADE_RUNNER_IMAGE": runner, "OFFLINE_UPGRADE_REGISTRY": "registry.example/internal"} {
		if env[name].Value != expected {
			t.Errorf("API did not receive %s", name)
		}
	}
	if value := env["POD_NAME"]; value.ValueFrom == nil || value.ValueFrom.FieldRef == nil || value.ValueFrom.FieldRef.FieldPath != "metadata.name" {
		t.Fatal("offline runner cannot identify its source API pod")
	}
}

func TestAPIOfflineRegistryDefaultsToClusterHub(t *testing.T) {
	a := offlineAPIForTest(t)
	t.Setenv("OFFLINE_UPGRADE_ENABLED", "true")
	a.cluster.Spec.ImageHub = &rainbondv1alpha1.ImageHub{Domain: "registry.example:5000", Namespace: "rainbond"}
	for _, env := range a.deployment().(*appsv1.Deployment).Spec.Template.Spec.Containers[0].Env {
		if env.Name == "OFFLINE_UPGRADE_REGISTRY" && env.Value == "registry.example:5000/rainbond" {
			return
		}
	}
	t.Fatal("offline image import ignored the cluster registry prefix")
}

func TestAPIOfflineMultipleReplicasRequireSharedClaim(t *testing.T) {
	a := offlineAPIForTest(t)
	t.Setenv("OFFLINE_UPGRADE_ENABLED", "true")
	replicas := int32(2)
	a.component.Spec.Replicas = &replicas
	if err := a.Before(); err == nil || !strings.Contains(err.Error(), "explicit shared PVC") {
		t.Fatalf("multiple API replicas accepted an automatically provisioned RWO claim: %v", err)
	}
	t.Setenv("OFFLINE_UPGRADE_PVC", "shared-offline-packages")
	if err := a.Before(); err != nil && strings.Contains(err.Error(), "explicit shared PVC") {
		t.Fatal("explicit shared claim was rejected")
	}
}
