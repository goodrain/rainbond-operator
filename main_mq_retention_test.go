package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/go-logr/logr"
	rainbond "github.com/goodrain/rainbond-operator/api/v1alpha1"
	"github.com/goodrain/rainbond-operator/controllers/handler"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

type startupMQRecorder struct {
	client.Client
	mqWrites      int
	patches       []map[string]interface{}
	listComponent *client.ObjectKey
	listedMQ      int
}

// The fake tracker cannot list an unstructured CR through a typed list. Supply
// the API's typed list projection while keeping the stored raw CR unchanged.
func (c *startupMQRecorder) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	if components, ok := list.(*rainbond.RbdComponentList); ok && c.listComponent != nil {
		component := &rainbond.RbdComponent{}
		if err := c.Client.Get(ctx, *c.listComponent, component); err != nil {
			return err
		}
		components.Items = []rainbond.RbdComponent{*component}
		c.listedMQ++
		return nil
	}
	return c.Client.List(ctx, list, opts...)
}

func (c *startupMQRecorder) Create(ctx context.Context, o client.Object, opts ...client.CreateOption) error {
	if o.GetName() == "rbd-mq" {
		c.mqWrites++
	}
	return c.Client.Create(ctx, o, opts...)
}
func (c *startupMQRecorder) Update(ctx context.Context, o client.Object, opts ...client.UpdateOption) error {
	if o.GetName() == "rbd-mq" {
		c.mqWrites++
	}
	return c.Client.Update(ctx, o, opts...)
}
func (c *startupMQRecorder) Patch(ctx context.Context, o client.Object, p client.Patch, opts ...client.PatchOption) error {
	if o.GetName() == "rbd-mq" {
		c.mqWrites++
	}
	raw, err := p.Data(o)
	if err != nil {
		return err
	}
	var fields map[string]interface{}
	if err = json.Unmarshal(raw, &fields); err != nil {
		return err
	}
	c.patches = append(c.patches, fields)
	return c.Client.Patch(ctx, o, p, opts...)
}
func (c *startupMQRecorder) Delete(ctx context.Context, o client.Object, opts ...client.DeleteOption) error {
	if o.GetName() == "rbd-mq" {
		c.mqWrites++
	}
	return c.Client.Delete(ctx, o, opts...)
}

func TestStartupRetentionPreservesRawMQBeforeHandlerValidation(t *testing.T) {
	for _, scenario := range []string{"valid", "wrong component", "wrong namespace", "wrong spec", "malformed", "empty", "case alias"} {
		t.Run(scenario, func(t *testing.T) {
			scheme := runtime.NewScheme()
			for _, add := range []func(*runtime.Scheme) error{corev1.AddToScheme, appsv1.AddToScheme, rainbond.AddToScheme} {
				if err := add(scheme); err != nil {
					t.Fatal(err)
				}
			}
			ns := "retained-region"
			image := "internal.invalid/rbd-mq:old@sha256:" + strings.Repeat("a", 64)
			object := &unstructured.Unstructured{Object: map[string]interface{}{"apiVersion": "rainbond.io/v1alpha1", "kind": "RbdComponent", "metadata": map[string]interface{}{"name": "rbd-mq", "namespace": ns, "uid": "component-original", "annotations": map[string]interface{}{operatorVersionAnnotation: "old-operator", operatorUpdateTimeAnnotation: "original-time", "keep": "original"}}, "spec": map[string]interface{}{"image": image, "replicas": int64(2), "priorityComponent": false, "args": []interface{}{}, "vendorExtension": map[string]interface{}{"empty": "", "zero": int64(0), "flag": false, "nullable": nil}}}}
			encoded, err := json.Marshal(object.Object["spec"])
			if err != nil {
				t.Fatal(err)
			}
			sum := sha256.Sum256(encoded)
			binding := map[string]interface{}{"schema_version": 1, "namespace": ns, "component_uid": "component-original", "deployment_uid": "deployment-original", "service_uid": "service-original", "container_name": "broker", "image": image, "spec_sha256": hex.EncodeToString(sum[:])}
			count := int32(2)
			dep := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "rbd-mq", Namespace: ns, UID: "deployment-original"}, Spec: appsv1.DeploymentSpec{Replicas: &count, Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"old": "broker"}}, Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{"old": "template"}}, Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "broker", Image: image}, {Name: "old-sidecar", Image: "internal.invalid/sidecar:v1"}}}}}}
			svc := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "rbd-mq", Namespace: ns, UID: "service-original"}}
			cluster := &rainbond.RainbondCluster{ObjectMeta: metav1.ObjectMeta{Name: "rainbondcluster", Namespace: ns}}
			cli := &startupMQRecorder{Client: fake.NewClientBuilder().WithScheme(scheme).WithObjects(object, dep, svc, cluster).Build()}
			before := &unstructured.Unstructured{}
			before.SetGroupVersionKind(rainbond.GroupVersion.WithKind("RbdComponent"))
			if err := cli.Get(context.Background(), client.ObjectKeyFromObject(object), before); err != nil {
				t.Fatal(err)
			}
			switch scenario {
			case "wrong component":
				binding["component_uid"] = "not-the-component"
			case "wrong namespace":
				binding["namespace"] = "other-region"
			case "wrong spec":
				binding["spec_sha256"] = strings.Repeat("b", 64)
			}
			raw, err := json.Marshal(binding)
			if err != nil {
				t.Fatal(err)
			}
			if scenario == "malformed" {
				raw = []byte("{")
			}
			if scenario == "empty" {
				raw = []byte("")
			}
			if scenario == "case alias" {
				raw = []byte(strings.Replace(string(raw), `"namespace":`, `"Namespace":`, 1))
			}
			t.Setenv("MQ_RETENTION_CONFIG", string(raw))
			t.Setenv("OPERATOR_VERSION", "new-operator")
			key := client.ObjectKeyFromObject(object)
			cli.listComponent = &key
			trigger := &rainbondClusterReconcileTrigger{Client: cli, Log: logr.Discard()}
			if scenario == "valid" || scenario == "malformed" {
				if err := trigger.Start(context.Background()); err != nil {
					t.Fatal(err)
				}
				if cli.listedMQ != 1 {
					t.Fatal("startup did not visit the retained component from its typed API list")
				}
			} else {
				trigger.triggerObjectReconcile(context.Background(), &rainbond.RbdComponent{ObjectMeta: metav1.ObjectMeta{Name: "rbd-mq", Namespace: ns}}, "new-operator", "RbdComponent")
			}
			after := &unstructured.Unstructured{}
			after.SetGroupVersionKind(rainbond.GroupVersion.WithKind("RbdComponent"))
			if err := cli.Get(context.Background(), client.ObjectKeyFromObject(object), after); err != nil {
				t.Fatal(err)
			}
			if cli.mqWrites != 0 || !reflect.DeepEqual(before.Object, after.Object) {
				t.Fatalf("startup %s changed retained raw MQ spec/metadata: writes=%d", scenario, cli.mqWrites)
			}
			typed := &rainbond.RbdComponent{}
			if err := cli.Get(context.Background(), client.ObjectKeyFromObject(object), typed); err != nil {
				t.Fatal(err)
			}
			h := handler.NewMQ(context.Background(), cli, typed, cluster)
			err = h.Before()
			if scenario == "valid" {
				if err != nil || len(h.Resources()) != 0 {
					t.Fatalf("startup invalidated original valid retention: %v", err)
				}
			} else if err == nil {
				t.Fatalf("%s binding was not refused after untouched startup", scenario)
			}
			if cli.mqWrites != 0 {
				t.Fatal("startup-to-handler path wrote MQ")
			}
		})
	}
}

func TestDefaultStartupPatchesMetadataWithoutDroppingRawSpec(t *testing.T) {
	t.Setenv("MQ_RETENTION_CONFIG", "cleanup")
	_ = os.Unsetenv("MQ_RETENTION_CONFIG")
	scheme := runtime.NewScheme()
	_ = rainbond.AddToScheme(scheme)
	for _, name := range []string{"rbd-api", "rbd-mq"} {
		t.Run(name, func(t *testing.T) {
			object := &unstructured.Unstructured{Object: map[string]interface{}{"apiVersion": "rainbond.io/v1alpha1", "kind": "RbdComponent", "metadata": map[string]interface{}{"name": name, "namespace": "region", "uid": name, "annotations": map[string]interface{}{"keep": "original"}}, "spec": map[string]interface{}{"image": "internal.invalid/component:v1", "args": []interface{}{}, "priorityComponent": false, "extension": map[string]interface{}{"zero": int64(0), "nullable": nil}}}}
			cli := &startupMQRecorder{Client: fake.NewClientBuilder().WithScheme(scheme).WithObjects(object).Build()}
			before := object.DeepCopy()
			trigger := &rainbondClusterReconcileTrigger{Client: cli, Log: logr.Discard()}
			trigger.triggerObjectReconcile(context.Background(), &rainbond.RbdComponent{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "region", UID: types.UID(name)}}, "new-operator", "RbdComponent")
			got := &unstructured.Unstructured{}
			got.SetGroupVersionKind(rainbond.GroupVersion.WithKind("RbdComponent"))
			if err := cli.Get(context.Background(), client.ObjectKeyFromObject(object), got); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(before.Object["spec"], got.Object["spec"]) {
				t.Fatal("typed startup update dropped unknown/empty spec fields")
			}
			if got.GetAnnotations()[operatorVersionAnnotation] != "new-operator" || got.GetAnnotations()["keep"] != "original" {
				t.Fatal("normal metadata trigger behavior changed")
			}
			if len(cli.patches) != 1 {
				t.Fatalf("startup did not use metadata-only patch: %d", len(cli.patches))
			}
			for _, patch := range cli.patches {
				if len(patch) != 1 || patch["metadata"] == nil {
					t.Fatal("startup patch contained nonmetadata fields")
				}
			}
		})
	}
}
