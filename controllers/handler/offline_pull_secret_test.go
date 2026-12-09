package handler

import (
	"testing"

	rainbondv1alpha1 "github.com/goodrain/rainbond-operator/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
)

func TestPriorityComponentUsesInternalCredentialsOnlyAfterMirroring(t *testing.T) {
	cluster := &rainbondv1alpha1.RainbondCluster{}
	cluster.Spec.ImageHub = &rainbondv1alpha1.ImageHub{Domain: "goodrain.me"}
	cluster.Status.ImagePullSecret = &corev1.LocalObjectReference{Name: "rbd-hub-credentials"}
	component := &rainbondv1alpha1.RbdComponent{}
	component.Spec.PriorityComponent = true
	component.Spec.Image = "registry.example/rbd-api:baseline"
	if len(imagePullSecrets(component, cluster)) != 0 {
		t.Fatal("external bootstrap component changed its credential behavior")
	}
	component.Spec.Image = "goodrain.me/rbd-api@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	if refs := imagePullSecrets(component, cluster); len(refs) != 1 || refs[0].Name != "rbd-hub-credentials" {
		t.Fatal("offline API replacement cannot authenticate to its internal registry")
	}
	component.Spec.Image = "goodrain.me.evil.example/rbd-api:tag"
	if len(imagePullSecrets(component, cluster)) != 0 {
		t.Fatal("registry hostname prefix was treated as internal")
	}
}
