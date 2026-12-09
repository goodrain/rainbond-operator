package handler

import (
	"encoding/json"
	"reflect"
	"testing"

	rainbondv1alpha1 "github.com/goodrain/rainbond-operator/api/v1alpha1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Existing RbdComponent fields are the durable source for identity projections.
// Updating only the image and recreating a handler must retain those fields.
func TestRegistryCoordinationIdentityProjectionsSurviveComponentImageUpdate(t *testing.T) {
	t.Setenv("IS_SQLLITE", "true")
	for _, tc := range []struct {
		name, env, secret, key, directory string
	}{
		{AppUIName, "CLEANUP_SYSTEM_COORDINATION_FILE", "existing-control", "console.json", "/var/run/cleanup-system-coordination"},
		{APIName, "CLEANUP_REGISTRY_PERMIT_KEY_FILE", "existing-permit", "key", "/var/run/cleanup-registry-permit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			component := &rainbondv1alpha1.RbdComponent{
				ObjectMeta: metav1.ObjectMeta{Name: tc.name, Namespace: "rbd-system"},
				Spec: rainbondv1alpha1.RbdComponentSpec{
					Image: "example.com/component:old",
					Env: []corev1.EnvVar{
						{Name: tc.env, Value: tc.directory + "/" + tc.key},
						{Name: "POD_NAME", ValueFrom: &corev1.EnvVarSource{FieldRef: &corev1.ObjectFieldSelector{FieldPath: "metadata.name"}}},
						{Name: "POD_UID", ValueFrom: &corev1.EnvVarSource{FieldRef: &corev1.ObjectFieldSelector{FieldPath: "metadata.uid"}}},
					},
					VolumeMounts: []corev1.VolumeMount{{Name: "coordination-identity", MountPath: tc.directory, ReadOnly: true}},
					Volumes: []corev1.Volume{{Name: "coordination-identity", VolumeSource: corev1.VolumeSource{
						Secret: &corev1.SecretVolumeSource{SecretName: tc.secret, Items: []corev1.KeyToPath{{Key: tc.key, Path: tc.key}}},
					}}},
				},
			}
			cluster := &rainbondv1alpha1.RainbondCluster{Spec: rainbondv1alpha1.RainbondClusterSpec{
				SuffixHTTPHost: "example.com", ImageHub: &rainbondv1alpha1.ImageHub{Domain: "goodrain.me"},
			}}
			for reconcile := 0; reconcile < 2; reconcile++ {
				serialized, err := json.Marshal(component)
				if err != nil {
					t.Fatal(err)
				}
				stored := &rainbondv1alpha1.RbdComponent{}
				if err := json.Unmarshal(serialized, stored); err != nil {
					t.Fatal(err)
				}
				if reconcile == 1 {
					stored.Spec.Image = "example.com/component:new"
				}
				var deployment *appsv1.Deployment
				if tc.name == AppUIName {
					handler := &appui{component: stored, cluster: cluster, labels: LabelsForRainbondComponent(stored)}
					deployment = handler.deploymentForAppUI().(*appsv1.Deployment)
				} else {
					handler := &api{component: stored, cluster: cluster, labels: LabelsForRainbondComponent(stored)}
					deployment = handler.deployment().(*appsv1.Deployment)
				}
				pod := deployment.Spec.Template.Spec
				container := pod.Containers[0]
				if container.Image != stored.Spec.Image {
					t.Fatal("component image update was not rendered")
				}
				for _, expected := range component.Spec.Env {
					actual, ok := findEnv(container.Env, expected.Name)
					if !ok || !reflect.DeepEqual(actual, expected) {
						t.Fatalf("identity env %s lost after reconcile %d", expected.Name, reconcile)
					}
				}
				foundMount, foundVolume := false, false
				for _, mount := range container.VolumeMounts {
					if mount.Name == "coordination-identity" {
						foundMount = reflect.DeepEqual(mount, component.Spec.VolumeMounts[0])
					}
				}
				for _, volume := range pod.Volumes {
					if volume.Name == "coordination-identity" {
						foundVolume = reflect.DeepEqual(volume, component.Spec.Volumes[0])
					}
				}
				if !foundMount || !foundVolume {
					t.Fatalf("read-only restricted Secret projection lost after reconcile %d", reconcile)
				}
				if container.ReadinessProbe == nil || container.LivenessProbe == nil {
					t.Fatal("identity projection must preserve component health probes")
				}
				component = stored
			}
		})
	}
}

func TestStandardComponentsDoNotRequireCoordinationIdentity(t *testing.T) {
	t.Setenv("IS_SQLLITE", "true")
	ui := newAppUIHandlerForTest(nil)
	apiComponent := &rainbondv1alpha1.RbdComponent{ObjectMeta: metav1.ObjectMeta{Name: APIName, Namespace: "rbd-system"}}
	apiHandler := &api{component: apiComponent, cluster: ui.cluster, labels: LabelsForRainbondComponent(apiComponent)}
	for _, deployment := range []*appsv1.Deployment{
		ui.deploymentForAppUI().(*appsv1.Deployment), apiHandler.deployment().(*appsv1.Deployment),
	} {
		for _, name := range []string{"CLEANUP_SYSTEM_COORDINATION_FILE", "CLEANUP_REGISTRY_PERMIT_KEY_FILE"} {
			if _, found := findEnv(deployment.Spec.Template.Spec.Containers[0].Env, name); found {
				t.Fatalf("standard component %s unexpectedly requires %s", deployment.Name, name)
			}
		}
	}
}
