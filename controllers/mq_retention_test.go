package controllers

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	rainbond "github.com/goodrain/rainbond-operator/api/v1alpha1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

type mqWriteRecorder struct {
	client.Client
	writes int
}

func (c *mqWriteRecorder) note(obj client.Object) {
	switch obj.(type) {
	case *appsv1.Deployment, *corev1.Service:
		if obj.GetName() == "rbd-mq" {
			c.writes++
		}
	}
}
func (c *mqWriteRecorder) Create(ctx context.Context, o client.Object, opts ...client.CreateOption) error {
	c.note(o)
	return c.Client.Create(ctx, o, opts...)
}
func (c *mqWriteRecorder) Update(ctx context.Context, o client.Object, opts ...client.UpdateOption) error {
	c.note(o)
	return c.Client.Update(ctx, o, opts...)
}
func (c *mqWriteRecorder) Patch(ctx context.Context, o client.Object, p client.Patch, opts ...client.PatchOption) error {
	c.note(o)
	return c.Client.Patch(ctx, o, p, opts...)
}
func (c *mqWriteRecorder) Delete(ctx context.Context, o client.Object, opts ...client.DeleteOption) error {
	c.note(o)
	return c.Client.Delete(ctx, o, opts...)
}

func retainedMQFixture(t *testing.T) (*RbdComponentReconciler, *mqWriteRecorder, *rainbond.RbdComponent, *appsv1.Deployment, *corev1.Service, map[string]interface{}) {
	t.Helper()
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{corev1.AddToScheme, appsv1.AddToScheme, rainbond.AddToScheme} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	ns := "custom-region"
	replicas := int32(3)
	controller := true
	original := "internal.invalid/custom/broker@sha256:" + strings.Repeat("a", 64)
	component := &rainbond.RbdComponent{ObjectMeta: metav1.ObjectMeta{Name: "rbd-mq", Namespace: ns, UID: "mq-component", Labels: map[string]string{"custom": "component"}}, Spec: rainbond.RbdComponentSpec{Image: original, Replicas: &replicas, Args: []string{"--original-arg"}, PriorityComponent: true}}
	dep := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "rbd-mq", Namespace: ns, UID: "mq-deployment", Labels: map[string]string{"custom": "deployment"}, Annotations: map[string]string{"custom": "keep"}, OwnerReferences: []metav1.OwnerReference{{APIVersion: "example.io/v1", Kind: "OriginalOwner", Name: "external-owner", UID: "original-owner", Controller: &controller}}}, Spec: appsv1.DeploymentSpec{Replicas: &replicas, Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"original-broker": "yes"}}, Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"original-broker": "yes"}, Annotations: map[string]string{"template": "keep"}}, Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "broker", Image: original, Args: []string{"--old"}}, {Name: "custom-sidecar", Image: "internal.invalid/sidecar:v1"}}, PriorityClassName: "original-priority", ServiceAccountName: "original-account"}}}}
	svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "rbd-mq", Namespace: ns, UID: "mq-service", Annotations: map[string]string{"service": "keep"}, OwnerReferences: dep.OwnerReferences}, Spec: corev1.ServiceSpec{ClusterIP: "10.0.0.27", Selector: map[string]string{"original-broker": "yes"}, Ports: []corev1.ServicePort{{Name: "old", Port: 6300}}}}
	cluster := &rainbond.RainbondCluster{ObjectMeta: metav1.ObjectMeta{Name: "rainbondcluster", Namespace: ns}}
	cluster.Spec.InstallVersion = "v6.12.0-release"
	objects := []client.Object{component, dep, svc, cluster}
	for _, name := range []string{"mq-one", "mq-two", "mq-three"} {
		objects = append(objects, &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, Labels: map[string]string{"original-broker": "yes"}}, Status: corev1.PodStatus{Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}}})
	}
	cli := &mqWriteRecorder{Client: fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()}
	// Compare actual persisted objects, including API type/default metadata,
	// rather than the pre-storage fixture representation.
	persistedDep := &appsv1.Deployment{}
	persistedSvc := &corev1.Service{}
	if err := cli.Get(context.Background(), client.ObjectKeyFromObject(dep), persistedDep); err != nil {
		t.Fatal(err)
	}
	if err := cli.Get(context.Background(), client.ObjectKeyFromObject(svc), persistedSvc); err != nil {
		t.Fatal(err)
	}
	dep, svc = persistedDep, persistedSvc
	raw := &unstructured.Unstructured{}
	raw.SetGroupVersionKind(rainbond.GroupVersion.WithKind("RbdComponent"))
	if err := cli.Get(context.Background(), client.ObjectKeyFromObject(component), raw); err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(raw.Object["spec"])
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(body)
	policy := map[string]interface{}{"schema_version": 1, "namespace": ns, "component_uid": string(component.UID), "deployment_uid": string(dep.UID), "service_uid": string(svc.UID), "container_name": "broker", "image": original, "spec_sha256": hex.EncodeToString(sum[:])}
	r := &RbdComponentReconciler{Client: cli, Scheme: scheme, Log: ctrl.Log.WithName("test"), Recorder: record.NewFakeRecorder(100)}
	return r, cli, component, dep, svc, policy
}
func setMQPolicy(t *testing.T, policy map[string]interface{}) {
	t.Helper()
	raw, err := json.Marshal(policy)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("MQ_RETENTION_CONFIG", string(raw))
	t.Setenv("DISABLE_LOG", "true")
}

func TestRetainedMQReconcileDoesNotWriteOriginalWorkloads(t *testing.T) {
	r, cli, component, dep, svc, policy := retainedMQFixture(t)
	setMQPolicy(t, policy)
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(component)}); err != nil {
			t.Fatal(err)
		}
	}
	currentDep := &appsv1.Deployment{}
	currentSvc := &corev1.Service{}
	if err := cli.Get(ctx, client.ObjectKeyFromObject(dep), currentDep); err != nil {
		t.Fatal(err)
	}
	if err := cli.Get(ctx, client.ObjectKeyFromObject(svc), currentSvc); err != nil {
		t.Fatal(err)
	}
	if cli.writes != 0 {
		t.Fatalf("retained MQ had %d workload mutations", cli.writes)
	}
	if !reflect.DeepEqual(dep, currentDep) || !reflect.DeepEqual(svc, currentSvc) {
		t.Fatal("MQ spec/template/sidecars/ownership/service drifted")
	}
	got := &rainbond.RbdComponent{}
	if err := cli.Get(ctx, client.ObjectKeyFromObject(component), got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Replicas != 3 || got.Status.ReadyReplicas != 3 {
		t.Fatalf("retained selector/replicas not used: %+v", got.Status)
	}
	if !reflect.DeepEqual(got.Spec, component.Spec) {
		t.Fatal("original component spec changed")
	}
}

func TestMQRetentionRefusalsNeverFallBackToResourceCreation(t *testing.T) {
	for _, scenario := range []string{"namespace", "component UID", "deployment UID", "service UID", "image", "spec hash", "missing deployment", "missing service", "deleting deployment", "malformed", "empty", "unknown field"} {
		t.Run(scenario, func(t *testing.T) {
			r, cli, component, dep, svc, policy := retainedMQFixture(t)
			ctx := context.Background()
			switch scenario {
			case "namespace":
				policy["namespace"] = "other-region"
			case "component UID":
				policy["component_uid"] = "wrong"
			case "deployment UID":
				policy["deployment_uid"] = "wrong"
			case "service UID":
				policy["service_uid"] = "wrong"
			case "image":
				policy["image"] = "internal.invalid/new-mq:v2"
			case "spec hash":
				policy["spec_sha256"] = strings.Repeat("b", 64)
			case "missing deployment":
				if err := cli.Client.Delete(ctx, dep); err != nil {
					t.Fatal(err)
				}
			case "missing service":
				if err := cli.Client.Delete(ctx, svc); err != nil {
					t.Fatal(err)
				}
			case "deleting deployment":
				dep.Finalizers = []string{"hold"}
				if err := cli.Client.Update(ctx, dep); err != nil {
					t.Fatal(err)
				}
				if err := cli.Client.Delete(ctx, dep); err != nil {
					t.Fatal(err)
				}
			case "unknown field":
				policy["guess"] = "not allowed"
			}
			setMQPolicy(t, policy)
			if scenario == "malformed" {
				t.Setenv("MQ_RETENTION_CONFIG", "{")
			}
			if scenario == "empty" {
				t.Setenv("MQ_RETENTION_CONFIG", "")
			}
			cli.writes = 0
			if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Namespace: component.Namespace, Name: component.Name}}); err != nil {
				t.Fatal(err)
			}
			if cli.writes != 0 {
				t.Fatalf("%s performed %d workload writes", scenario, cli.writes)
			}
			got := &rainbond.RbdComponent{}
			if err := cli.Get(ctx, client.ObjectKeyFromObject(component), got); err != nil {
				t.Fatal(err)
			}
			_, condition := got.Status.GetCondition(rainbond.RbdComponentReady)
			if condition == nil || condition.Status != corev1.ConditionFalse || condition.Reason != "PrerequisitesFailed" {
				t.Fatalf("%s did not fail closed: %+v", scenario, condition)
			}
		})
	}
}
