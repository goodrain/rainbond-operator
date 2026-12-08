package k8sutil

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"

	v2 "github.com/goodrain/rainbond-operator/api/v2"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/apiutil"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

const APIVersion = "apisix.apache.org/v2"
const ApisixTls = "ApisixTls"

func TestCreateApisixGlobalRule(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := v2.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	runtimeClient := fake.NewClientBuilder().WithScheme(scheme).Build()
	globalRule := testApisixGlobalRule()
	ctx := context.Background()

	if err := runtimeClient.Create(ctx, globalRule); err != nil {
		t.Fatalf("create global rule: %v", err)
	}
	var stored v2.ApisixGlobalRule
	if err := runtimeClient.Get(ctx, client.ObjectKeyFromObject(globalRule), &stored); err != nil {
		t.Fatalf("get global rule: %v", err)
	}
	if !reflect.DeepEqual(stored.Spec, globalRule.Spec) {
		t.Fatalf("global rule spec changed: got %#v, want %#v", stored.Spec, globalRule.Spec)
	}
}

func TestCreateUnregisteredApisixGlobalRuleSendsNoRequests(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	config := &rest.Config{Host: server.URL}
	mapper, err := apiutil.NewDynamicRESTMapper(config, apiutil.WithLazyDiscovery)
	if err != nil {
		t.Fatal(err)
	}
	runtimeClient, err := client.New(config, client.Options{Scheme: runtime.NewScheme(), Mapper: mapper})
	if err != nil {
		t.Fatal(err)
	}

	err = runtimeClient.Create(context.Background(), testApisixGlobalRule())
	if !runtime.IsNotRegisteredError(err) {
		t.Fatalf("expected an unregistered type error, got %v", err)
	}
	if got := requests.Load(); got != 0 {
		t.Fatalf("unregistered type sent %d HTTP requests", got)
	}
}

func testApisixGlobalRule() *v2.ApisixGlobalRule {
	return &v2.ApisixGlobalRule{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "apisix-monitor",
			Namespace: "rbd-system",
		},
		TypeMeta: metav1.TypeMeta{
			Kind:       "ApisixGlobalRule",
			APIVersion: APIVersion,
		},
		Spec: v2.ApisixGlobalRuleSpec{
			Plugins: []v2.ApisixRoutePlugin{
				{
					Name:   "prometheus",
					Enable: true,
					Config: v2.ApisixRoutePluginConfig{
						"prefer_name": "true",
					},
				},
			},
		},
	}
}
