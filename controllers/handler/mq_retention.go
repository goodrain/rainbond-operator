package handler

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/docker/distribution/reference"
	rainbond "github.com/goodrain/rainbond-operator/api/v1alpha1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const mqRetentionEnv = "MQ_RETENTION_CONFIG"

// mqRetention binds a deliberate read-only handoff to existing identities.
// It contains no credentials or complete component environment values.
type mqRetention struct {
	SchemaVersion int    `json:"schema_version"`
	Namespace     string `json:"namespace"`
	ComponentUID  string `json:"component_uid"`
	DeploymentUID string `json:"deployment_uid"`
	ServiceUID    string `json:"service_uid"`
	ContainerName string `json:"container_name"`
	Image         string `json:"image"`
	SpecSHA256    string `json:"spec_sha256"`
}

func readMQRetention() (*mqRetention, error) {
	raw, present := os.LookupEnv(mqRetentionEnv)
	if !present {
		return nil, nil
	}
	refusal := fmt.Errorf("MQ retention configuration is invalid; supply the reviewed existing identity binding")
	if len(raw) == 0 || len(raw) > 8192 {
		return nil, refusal
	}
	// Reject duplicate top-level keys rather than choosing a last interpretation.
	scan := json.NewDecoder(strings.NewReader(raw))
	token, err := scan.Token()
	if err != nil || token != json.Delim('{') {
		return nil, refusal
	}
	seen := map[string]bool{}
	allowed := map[string]bool{"schema_version": true, "namespace": true, "component_uid": true, "deployment_uid": true, "service_uid": true, "container_name": true, "image": true, "spec_sha256": true}
	for scan.More() {
		key, err := scan.Token()
		if err != nil {
			return nil, refusal
		}
		name, ok := key.(string)
		if !ok || !allowed[name] || seen[name] {
			return nil, refusal
		}
		seen[name] = true
		var value json.RawMessage
		if err := scan.Decode(&value); err != nil {
			return nil, refusal
		}
	}
	if token, err = scan.Token(); err != nil || token != json.Delim('}') {
		return nil, refusal
	}
	if _, err = scan.Token(); err != io.EOF {
		return nil, refusal
	}
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	var binding mqRetention
	if decoder.Decode(&binding) != nil || binding.SchemaVersion != 1 || len(validation.IsDNS1123Label(binding.Namespace)) != 0 || len(validation.IsDNS1123Label(binding.ContainerName)) != 0 {
		return nil, refusal
	}
	for _, uid := range []string{binding.ComponentUID, binding.DeploymentUID, binding.ServiceUID} {
		if uid == "" || len(uid) > 128 || strings.TrimSpace(uid) != uid || strings.ContainsAny(uid, "\x00\r\n") {
			return nil, refusal
		}
	}
	if binding.Image == "" || len(binding.Image) > 2048 || strings.ContainsAny(binding.Image, "\x00\r\n") {
		return nil, refusal
	}
	if _, err := reference.ParseNormalizedNamed(binding.Image); err != nil {
		return nil, refusal
	}
	digest, err := hex.DecodeString(binding.SpecSHA256)
	if err != nil || len(digest) != sha256.Size || binding.SpecSHA256 != strings.ToLower(binding.SpecSHA256) {
		return nil, refusal
	}
	return &binding, nil
}

func (m *mq) retainedDeployment(binding *mqRetention) (*appsv1.Deployment, error) {
	if m.component.Name != MQName || string(m.component.UID) != binding.ComponentUID {
		return nil, fmt.Errorf("MQ retention component identity differs; do not create or replace the broker")
	}
	// Use the actual API's raw spec. A typed round trip would omit unknown and
	// zero fields and weaken the captured-spec binding. encoding/json is also
	// the encoder used by Helm's toJson before sha256sum.
	raw := &unstructured.Unstructured{}
	raw.SetGroupVersionKind(rainbond.GroupVersion.WithKind("RbdComponent"))
	key := client.ObjectKey{Namespace: m.component.Namespace, Name: MQName}
	if err := m.client.Get(m.ctx, key, raw); err != nil {
		return nil, fmt.Errorf("MQ retention cannot inspect the original component")
	}
	if string(raw.GetUID()) != binding.ComponentUID || raw.GetDeletionTimestamp() != nil {
		return nil, fmt.Errorf("MQ retention component is missing, deleting or replaced")
	}
	spec, ok := raw.Object["spec"].(map[string]interface{})
	if !ok || len(spec) == 0 {
		return nil, fmt.Errorf("MQ retention original component spec is unavailable")
	}
	encoded, err := json.Marshal(spec)
	if err != nil {
		return nil, fmt.Errorf("MQ retention cannot encode the original component spec")
	}
	sum := sha256.Sum256(encoded)
	if hex.EncodeToString(sum[:]) != binding.SpecSHA256 {
		return nil, fmt.Errorf("MQ retention original component spec changed; regenerate only from reviewed live state")
	}
	deployment := &appsv1.Deployment{}
	if err := m.client.Get(m.ctx, key, deployment); err != nil {
		return nil, fmt.Errorf("MQ retention requires the original Deployment; automatic broker creation is disabled")
	}
	if string(deployment.UID) != binding.DeploymentUID || deployment.DeletionTimestamp != nil {
		return nil, fmt.Errorf("MQ retention Deployment is deleting or has another UID")
	}
	if deployment.Spec.Replicas == nil || *deployment.Spec.Replicas < 1 {
		return nil, fmt.Errorf("MQ retention requires a running broker replica declaration")
	}
	selector, err := metav1.LabelSelectorAsSelector(deployment.Spec.Selector)
	if err != nil || selector.Empty() {
		return nil, fmt.Errorf("MQ retention original Deployment selector is unavailable")
	}
	found := false
	for _, container := range deployment.Spec.Template.Spec.Containers {
		if container.Name == binding.ContainerName {
			found = container.Image == binding.Image
			break
		}
	}
	if !found {
		return nil, fmt.Errorf("MQ retention original broker container image differs; do not rewrite its reference")
	}
	service := &corev1.Service{}
	if err := m.client.Get(m.ctx, key, service); err != nil {
		return nil, fmt.Errorf("MQ retention requires the original Service; automatic replacement is disabled")
	}
	if string(service.UID) != binding.ServiceUID || service.DeletionTimestamp != nil {
		return nil, fmt.Errorf("MQ retention Service is deleting or has another UID")
	}
	return deployment, nil
}

// MQRetentionProtectsStartup prevents metadata/spec trigger writes before the
// handler can validate an explicitly retained MQ. Invalid declarations also
// return an error so startup cannot write first and rely on a later refusal.
func MQRetentionProtectsStartup(component *rainbond.RbdComponent) (bool, error) {
	if component == nil || component.Name != MQName {
		return false, nil
	}
	binding, err := readMQRetention()
	if err != nil {
		return true, err
	}
	if binding == nil {
		return false, nil
	}
	return binding.Namespace == component.Namespace || binding.ComponentUID == string(component.UID), nil
}
