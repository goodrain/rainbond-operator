package handler

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"

	"k8s.io/apimachinery/pkg/util/intstr"

	"github.com/goodrain/rainbond-operator/util/commonutil"
	"github.com/goodrain/rainbond-operator/util/constants"
	"github.com/goodrain/rainbond-operator/util/rbdutil"

	rainbondv1alpha1 "github.com/goodrain/rainbond-operator/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	networkingv1beta1 "k8s.io/api/networking/v1beta1"
	k8sErrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	// DefaultResourceRequestCPU defines the default CPU request for components
	DefaultResourceRequestCPU = "100m"
	// DefaultResourceRequestMemory defines the default memory request for components
	DefaultResourceRequestMemory = "256Mi"
	// DefaultResourceLimitCPU defines the default CPU limit for components
	DefaultResourceLimitCPU = "4"
	// DefaultResourceLimitMemory defines the default memory limit for components
	DefaultResourceLimitMemory = "8Gi"
	// DefaultResourceRequestEphemeralStorage defines the default ephemeral storage request for components
	DefaultResourceRequestEphemeralStorage = "256Mi"
)

// ErrNoDBEndpoints -
var ErrNoDBEndpoints = errors.New("no ready endpoints for DB were found")

const (
	// EtcdSSLPath ssl file path for etcd
	EtcdSSLPath = "/run/ssl/etcd"
	// RegionDatabaseName -
	RegionDatabaseName = "region"
	// ConsoleDatabaseName -
	ConsoleDatabaseName = "console"
)

// pvcParameters holds parameters to create pvc.
type pvcParameters struct {
	storageClassName string
	storageRequest   *int32
}

// LabelsForRainbondComponent returns the labels for the sub resources of rbdcomponent.
func LabelsForRainbondComponent(cpt *rainbondv1alpha1.RbdComponent) map[string]string {
	labels := rbdutil.LabelsForRainbond(nil)
	labels["name"] = cpt.Name
	return labels
}

func isUIDBReady(ctx context.Context, cli client.Client, cpt *rainbondv1alpha1.RbdComponent, cluster *rainbondv1alpha1.RainbondCluster) error {
	if cluster.Spec.UIDatabase != nil {
		return nil
	}

	dbcpt := &rainbondv1alpha1.RbdComponent{}
	if err := cli.Get(ctx, types.NamespacedName{Namespace: cpt.Namespace, Name: DBName}, dbcpt); err != nil {
		return err
	}

	if dbcpt.Status.ReadyReplicas == 0 {
		return errors.New("no ready replicas for rbdcomponent rbd-db")
	}

	return nil
}

func getDefaultDBInfo(ctx context.Context, cli client.Client, in *rainbondv1alpha1.Database, namespace, name string) (*rainbondv1alpha1.Database, error) {
	if in != nil {
		// use custom db
		return in, nil
	}

	secret := &corev1.Secret{}
	if err := cli.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, secret); err != nil {
		if !k8sErrors.IsNotFound(err) {
			return nil, fmt.Errorf("get secret %s/%s: %v", name, namespace, err)
		}
		return nil, NewIgnoreError(fmt.Sprintf("secret %s/%s not fount: %v", name, namespace, err))
	}
	user := string(secret.Data[mysqlUserKey])
	pass := string(secret.Data[mysqlPasswordKey])

	return &rainbondv1alpha1.Database{
		Host:     dbhost,
		Port:     3306,
		Username: user,
		Password: pass,
	}, nil
}

func etcdSecret(ctx context.Context, cli client.Client, cluster *rainbondv1alpha1.RainbondCluster) (*corev1.Secret, error) {
	if cluster.Spec.EtcdConfig == nil || cluster.Spec.EtcdConfig.SecretName == "" {
		// SecretName is empty, not using TLS.
		return nil, nil
	}
	secret := &corev1.Secret{}
	if err := cli.Get(ctx, types.NamespacedName{Namespace: cluster.Namespace, Name: cluster.Spec.EtcdConfig.SecretName}, secret); err != nil {
		return nil, err
	}
	return secret, nil
}
func getSecret(ctx context.Context, client client.Client, namespace, name string) (*corev1.Secret, error) {
	secret := &corev1.Secret{}
	if err := client.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, secret); err != nil {
		return nil, err
	}
	return secret, nil
}

func etcdEndpoints(cluster *rainbondv1alpha1.RainbondCluster) []string {
	if cluster.Spec.EtcdConfig == nil {
		return []string{"http://rbd-etcd:2379"}
	}
	return cluster.Spec.EtcdConfig.Endpoints
}

func volumeByEtcd(etcdSecret *corev1.Secret) (corev1.Volume, corev1.VolumeMount) {
	volume := corev1.Volume{
		Name: "etcdssl",
		VolumeSource: corev1.VolumeSource{
			Secret: &corev1.SecretVolumeSource{
				SecretName: etcdSecret.Name,
			},
		}}
	mount := corev1.VolumeMount{
		Name:      "etcdssl",
		MountPath: EtcdSSLPath,
	}
	return volume, mount
}

func volumeByContainerdSocket() (corev1.Volume, corev1.VolumeMount) {
	volume := corev1.Volume{
		Name: "containerdsock",
		VolumeSource: corev1.VolumeSource{
			HostPath: &corev1.HostPathVolumeSource{
				Path: "/run/containerd/containerd.sock",
			},
		},
	}
	mount := corev1.VolumeMount{
		Name:      "containerdsock",
		MountPath: "/run/containerd/containerd.sock",
	}
	return volume, mount
}

func volumeByDockerSocket() (corev1.Volume, corev1.VolumeMount) {
	volume := corev1.Volume{
		Name: "dockersock",
		VolumeSource: corev1.VolumeSource{
			HostPath: &corev1.HostPathVolumeSource{
				Path: "/var/run/docker.sock",
			},
		},
	}
	mount := corev1.VolumeMount{
		Name:      "dockersock",
		MountPath: "/var/run/docker.sock",
	}
	return volume, mount
}

func volumeByAPISecret(apiServerSecret *corev1.Secret) (corev1.Volume, corev1.VolumeMount) {
	volume := corev1.Volume{
		Name: "region-api-ssl",
		VolumeSource: corev1.VolumeSource{
			Secret: &corev1.SecretVolumeSource{
				SecretName: apiServerSecret.Name,
			},
		}}
	mount := corev1.VolumeMount{
		Name:      "region-api-ssl",
		MountPath: "/etc/goodrain/region.goodrain.me/ssl/",
	}
	return volume, mount
}

func etcdSSLArgs() []string {
	return []string{}
}

func storageClassNameFromLocalPath() *pvcParameters {
	// Check environment variable first, fall back to local-path
	scName := os.Getenv("STORAGE_CLASS_NAME")
	if scName == "" {
		scName = "local-path"
	}
	return &pvcParameters{
		storageClassName: scName,
	}
}

func setStorageCassName(ctx context.Context, cli client.Client, ns string, obj interface{}) error {
	storageClassRWOer, ok := obj.(StorageClassRWOer)
	if ok {
		sc := storageClassNameFromLocalPath()
		storageClassRWOer.SetStorageClassNameRWO(sc)
	}
	return nil
}

func createPersistentVolumeClaimRWO(ns, claimName string, pvcParameters *pvcParameters, labels map[string]string, storageRequest int64) *corev1.PersistentVolumeClaim {
	accessModes := []corev1.PersistentVolumeAccessMode{
		corev1.ReadWriteOnce,
	}
	return createPersistentVolumeClaim(ns, claimName, accessModes, pvcParameters, labels, storageRequest)
}

func createPersistentVolumeClaim(ns, claimName string, accessModes []corev1.PersistentVolumeAccessMode, pvcParameters *pvcParameters, labels map[string]string, storageRequest int64) *corev1.PersistentVolumeClaim {
	if pvcParameters.storageRequest != nil && storageRequest == 0 {
		storageRequest = int64(*pvcParameters.storageRequest)
	}
	size := resource.NewQuantity(storageRequest*1024*1024*1024, resource.BinarySI)
	pvc := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{
			Name:      claimName,
			Namespace: ns,
			Labels:    labels,
		},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes: accessModes,
			Resources: corev1.ResourceRequirements{
				Requests: map[corev1.ResourceName]resource.Quantity{
					corev1.ResourceStorage: *size,
				},
			},
			StorageClassName: commonutil.String(pvcParameters.storageClassName),
		},
	}

	return pvc
}

func getNodeNames(cli client.Client) ([]string, error) {
	nodeList := &corev1.NodeList{}
	if err := cli.List(context.Background(), nodeList); err != nil {
		return nil, err
	}

	var nodeNames []string
	for _, n := range nodeList.Items {
		nodeNames = append(nodeNames, n.Name)
	}
	return nodeNames, nil
}

func getNodeInfo(cli client.Client) (*corev1.NodeList, error) {
	nodeList := &corev1.NodeList{}
	if err := cli.List(context.Background(), nodeList); err != nil {
		return nil, err
	}
	return nodeList, nil
}

func affinityForRequiredNodes(nodeNames []string) *corev1.Affinity {
	return &corev1.Affinity{
		NodeAffinity: &corev1.NodeAffinity{
			RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{
				NodeSelectorTerms: []corev1.NodeSelectorTerm{
					{
						// You cannot use matchFields directly to select multiple nodes.
						// When nodes have no labels, there will be problems.
						// More info: https://github.com/kubernetes/kubernetes/issues/78238#issuecomment-495373236
						MatchExpressions: []corev1.NodeSelectorRequirement{
							{
								Key:      "kubernetes.io/hostname",
								Operator: corev1.NodeSelectorOpIn,
								Values:   nodeNames,
							},
						},
					},
					{
						MatchExpressions: []corev1.NodeSelectorRequirement{
							{
								Key:      "k3s.io/hostname",
								Operator: corev1.NodeSelectorOpIn,
								Values:   nodeNames,
							},
						},
					},
				},
			},
		},
	}
}

func copyLabels(m map[string]string) map[string]string {
	cp := make(map[string]string)
	for k, v := range m {
		cp[k] = v
	}

	return cp
}

func hostsAliases(cluster *rainbondv1alpha1.RainbondCluster) []corev1.HostAlias {
	if cluster == nil {
		return nil
	}

	domain := rbdutil.GetImageRepositoryDomain(cluster)
	hostname := domain
	if host, _, err := net.SplitHostPort(domain); err == nil {
		hostname = host
	}
	if hostname != constants.DefImageRepository {
		return nil
	}

	gatewayIP := cluster.InnerGatewayIngressIP()
	if gatewayIP == "" {
		return nil
	}

	return []corev1.HostAlias{
		{
			IP:        gatewayIP,
			Hostnames: []string{hostname},
		},
	}
}

func listPods(ctx context.Context, cli client.Client, namespace string, labels map[string]string) ([]corev1.Pod, error) {
	podList := &corev1.PodList{}
	var opts []client.ListOption
	opts = append(opts, client.InNamespace(namespace))
	opts = append(opts, client.MatchingLabels(labels))
	if err := cli.List(ctx, podList, opts...); err != nil {
		return nil, err
	}
	if len(podList.Items) == 0 {
		log.V(6).Info("pod list is empty", "labels", labels)
	}
	return podList.Items, nil
}

func getStorageRequest(env string, defSize int64) int64 {
	storageRequest, _ := strconv.ParseInt(os.Getenv(env), 10, 64)
	if storageRequest == 0 {
		storageRequest = defSize
	}
	return storageRequest
}

func imagePullSecrets(cpt *rainbondv1alpha1.RbdComponent, cluster *rainbondv1alpha1.RainbondCluster) []corev1.LocalObjectReference {
	// pirority component does not support pulling images with credentials
	if cpt.Spec.PriorityComponent {
		// Bootstrap images can be public. Once an offline update mirrors a
		// priority component into the configured hub, its pull needs hub auth.
		if cluster.Spec.ImageHub == nil || cluster.Spec.ImageHub.Domain == "" || !strings.HasPrefix(cpt.Spec.Image, strings.TrimSuffix(cluster.Spec.ImageHub.Domain, "/")+"/") {
			return nil
		}
	}
	if cluster.Status.ImagePullSecret == nil {
		return nil
	}
	return []corev1.LocalObjectReference{
		*cluster.Status.ImagePullSecret,
	}
}

func mergeArgs(commonArgs, priorityArgs []string) []string {
	prioritySet := make(map[string]struct{})
	for _, arg := range priorityArgs {
		prioritySet[strings.Split(arg, "=")[0]] = struct{}{}
	}
	for _, arg := range commonArgs {
		key := strings.Split(arg, "=")[0]
		if _, ok := prioritySet[key]; ok {
			continue
		}
		priorityArgs = append(priorityArgs, arg)
	}
	return priorityArgs
}

func mergeEnvs(commonEnvs, priorityEnvs []corev1.EnvVar) []corev1.EnvVar {
	envSet := make(map[string]struct{})
	for _, env := range priorityEnvs {
		envSet[env.Name] = struct{}{}
	}
	for _, env := range commonEnvs {
		if _, ok := envSet[env.Name]; ok {
			continue
		}
		priorityEnvs = append(priorityEnvs, env)
	}
	return priorityEnvs
}

func mergeResources(commonResources, priorityResources corev1.ResourceRequirements) corev1.ResourceRequirements {
	if priorityResources.Requests != nil {
		commonResources.Requests = priorityResources.Requests
	}
	if priorityResources.Limits != nil {
		commonResources.Limits = priorityResources.Limits
	}
	return commonResources
}

func mergeVolumes(commonVolumes, priorityVolumes []corev1.Volume) []corev1.Volume {
	set := make(map[string]struct{})
	for _, vol := range priorityVolumes {
		set[vol.Name] = struct{}{}
	}
	for _, vol := range commonVolumes {
		if _, ok := set[vol.Name]; ok {
			continue
		}
		priorityVolumes = append(priorityVolumes, vol)
	}
	return priorityVolumes
}

func mergeVolumeMounts(commonMountVolumes, priorityMountVolumes []corev1.VolumeMount) []corev1.VolumeMount {
	set := make(map[string]struct{})
	for _, vol := range priorityMountVolumes {
		set[vol.Name] = struct{}{}
	}
	for _, vol := range commonMountVolumes {
		if _, ok := set[vol.Name]; ok {
			continue
		}
		priorityMountVolumes = append(priorityMountVolumes, vol)
	}
	return priorityMountVolumes
}

// mergeAffinity merges the component affinity with the default affinity.
// Component affinity takes priority over default affinity.
func mergeAffinity(defaultAffinity, componentAffinity *corev1.Affinity) *corev1.Affinity {
	if componentAffinity != nil {
		return componentAffinity
	}
	return defaultAffinity
}

func createIngress(name, namespace string, annotations, labels map[string]string, serviceName, servicePortName string) *networkingv1.Ingress {
	return &networkingv1.Ingress{
		ObjectMeta: createIngressMeta(name, namespace, annotations, labels),
		Spec: networkingv1.IngressSpec{
			DefaultBackend: &networkingv1.IngressBackend{
				Service: &networkingv1.IngressServiceBackend{
					Name: serviceName,
					Port: networkingv1.ServiceBackendPort{
						Name: servicePortName,
					},
				},
			},
		},
	}
}

func createLegacyIngress(name, namespace string, annotations, labels map[string]string, serviceName string, servicePort intstr.IntOrString) *networkingv1beta1.Ingress {
	return &networkingv1beta1.Ingress{
		ObjectMeta: createIngressMeta(name, namespace, annotations, labels),
		Spec: networkingv1beta1.IngressSpec{
			Backend: &networkingv1beta1.IngressBackend{
				ServiceName: serviceName,
				ServicePort: servicePort,
			},
		},
	}
}

func createIngressMeta(name, namespace string, annotations, labels map[string]string) metav1.ObjectMeta {
	return metav1.ObjectMeta{
		Name:        name,
		Namespace:   namespace,
		Annotations: annotations,
		Labels:      labels,
	}
}

// FormatYAMLConfig 将 YAML 配置中的 tab 替换为空格，确保 YAML 格式正确
func FormatYAMLConfig(config string) string {
	return strings.ReplaceAll(config, "\t", "  ")
}

// setDefaultResources sets default resource requests and limits if not specified
// Returns a ResourceRequirements with default requests of 100m CPU, 256Mi memory,
// and 256Mi ephemeral storage, plus default limits of 4 CPU cores and 8Gi memory.
func setDefaultResources(resources corev1.ResourceRequirements) corev1.ResourceRequirements {
	result := resources.DeepCopy()

	// Initialize Requests and Limits maps if nil
	if result.Requests == nil {
		result.Requests = make(corev1.ResourceList)
	}
	if result.Limits == nil {
		result.Limits = make(corev1.ResourceList)
	}

	// Set default CPU request if not specified
	if _, exists := result.Requests[corev1.ResourceCPU]; !exists {
		result.Requests[corev1.ResourceCPU] = resource.MustParse(DefaultResourceRequestCPU)
	}

	// Set default memory request if not specified
	if _, exists := result.Requests[corev1.ResourceMemory]; !exists {
		result.Requests[corev1.ResourceMemory] = resource.MustParse(DefaultResourceRequestMemory)
	}

	// Set default ephemeral storage request if not specified
	if _, exists := result.Requests[corev1.ResourceEphemeralStorage]; !exists {
		result.Requests[corev1.ResourceEphemeralStorage] = resource.MustParse(DefaultResourceRequestEphemeralStorage)
	}

	// Set default CPU limit if not specified
	if _, exists := result.Limits[corev1.ResourceCPU]; !exists {
		result.Limits[corev1.ResourceCPU] = resource.MustParse(DefaultResourceLimitCPU)
	}

	// Set default memory limit if not specified
	if _, exists := result.Limits[corev1.ResourceMemory]; !exists {
		result.Limits[corev1.ResourceMemory] = resource.MustParse(DefaultResourceLimitMemory)
	}

	return *result
}
