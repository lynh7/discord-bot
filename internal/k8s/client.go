package k8s

import (
	"context"
	"fmt"
	"sort"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	metricsv1beta1 "k8s.io/metrics/pkg/client/clientset/versioned"
)

// Client wraps both the core and metrics clientsets.
type Client struct {
	core    *kubernetes.Clientset
	metrics *metricsv1beta1.Clientset
}

func NewClient(kubeconfigPath string) (*Client, error) {
	var cfg *rest.Config
	var err error

	if kubeconfigPath == "" {
		cfg, err = rest.InClusterConfig()
	} else {
		cfg, err = clientcmd.BuildConfigFromFlags("", kubeconfigPath)
	}
	if err != nil {
		return nil, fmt.Errorf("build rest config: %w", err)
	}

	core, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return nil, err
	}
	mc, err := metricsv1beta1.NewForConfig(cfg)
	if err != nil {
		return nil, err
	}
	return &Client{core: core, metrics: mc}, nil
}

// NodeSummary aggregates per-node health data.
type NodeSummary struct {
	Name        string
	Ready       bool
	CPUCores    int64  // milli-cores
	MemBytes    int64
	Roles       []string
}

// PodSummary is a condensed pod status.
type PodSummary struct {
	Name      string
	Namespace string
	Phase     corev1.PodPhase
	Ready     bool
	Restarts  int32
}

// PVSummary summarises PersistentVolume state.
type PVSummary struct {
	Name     string
	Capacity string
	Phase    string
	Claim    string
}

// GetNodes returns all nodes with ready status.
func (c *Client) GetNodes(ctx context.Context) ([]NodeSummary, error) {
	nodeList, err := c.core.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}

	nodeMetrics, _ := c.metrics.MetricsV1beta1().NodeMetricses().List(ctx, metav1.ListOptions{})
	metricsMap := map[string]int64{}
	memMetricsMap := map[string]int64{}
	if nodeMetrics != nil {
		for _, nm := range nodeMetrics.Items {
			metricsMap[nm.Name] = nm.Usage.Cpu().MilliValue()
			memMetricsMap[nm.Name] = nm.Usage.Memory().Value()
		}
	}

	var summaries []NodeSummary
	for _, n := range nodeList.Items {
		ready := false
		for _, cond := range n.Status.Conditions {
			if cond.Type == corev1.NodeReady && cond.Status == corev1.ConditionTrue {
				ready = true
			}
		}
		var roles []string
		for k := range n.Labels {
			if k == "node-role.kubernetes.io/control-plane" || k == "node-role.kubernetes.io/master" {
				roles = append(roles, "control-plane")
			} else if k == "node-role.kubernetes.io/worker" {
				roles = append(roles, "worker")
			}
		}
		summaries = append(summaries, NodeSummary{
			Name:     n.Name,
			Ready:    ready,
			CPUCores: metricsMap[n.Name],
			MemBytes: memMetricsMap[n.Name],
			Roles:    roles,
		})
	}
	return summaries, nil
}

// GetPodsByNamespace returns pod counts grouped by namespace.
func (c *Client) GetPodsByNamespace(ctx context.Context) (map[string]int, error) {
	pods, err := c.core.CoreV1().Pods("").List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	counts := map[string]int{}
	for _, p := range pods.Items {
		counts[p.Namespace]++
	}
	return counts, nil
}

// GetFailedPods returns pods not in Running or Succeeded phase.
func (c *Client) GetFailedPods(ctx context.Context) ([]PodSummary, error) {
	pods, err := c.core.CoreV1().Pods("").List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	var failed []PodSummary
	for _, p := range pods.Items {
		if p.Status.Phase != corev1.PodRunning && p.Status.Phase != corev1.PodSucceeded {
			failed = append(failed, podToSummary(p))
		}
	}
	return failed, nil
}

// GetHighRestartPods returns pods with restarts in last 24h (approximated via total restarts).
func (c *Client) GetHighRestartPods(ctx context.Context, threshold int32) ([]PodSummary, error) {
	cutoff := time.Now().Add(-24 * time.Hour)
	pods, err := c.core.CoreV1().Pods("").List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	var high []PodSummary
	for _, p := range pods.Items {
		var totalRestarts int32
		for _, cs := range p.Status.ContainerStatuses {
			totalRestarts += cs.RestartCount
			// If last termination was recent, count it
			if cs.LastTerminationState.Terminated != nil {
				if cs.LastTerminationState.Terminated.FinishedAt.After(cutoff) {
					high = append(high, podToSummary(p))
					break
				}
			}
		}
		if totalRestarts >= threshold {
			ps := podToSummary(p)
			ps.Restarts = totalRestarts
			high = append(high, ps)
		}
	}
	return high, nil
}

// GetPVs returns all PersistentVolumes.
func (c *Client) GetPVs(ctx context.Context) ([]PVSummary, error) {
	pvs, err := c.core.CoreV1().PersistentVolumes().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	var summaries []PVSummary
	for _, pv := range pvs.Items {
		claim := ""
		if pv.Spec.ClaimRef != nil {
			claim = fmt.Sprintf("%s/%s", pv.Spec.ClaimRef.Namespace, pv.Spec.ClaimRef.Name)
		}
		cap := pv.Spec.Capacity[corev1.ResourceStorage]
		summaries = append(summaries, PVSummary{
			Name:     pv.Name,
			Capacity: cap.String(),
			Phase:    string(pv.Status.Phase),
			Claim:    claim,
		})
	}
	// Sort by phase (Bound first)
	sort.Slice(summaries, func(i, j int) bool {
		return summaries[i].Phase < summaries[j].Phase
	})
	return summaries, nil
}

func podToSummary(p corev1.Pod) PodSummary {
	ready := false
	for _, cond := range p.Status.Conditions {
		if cond.Type == corev1.PodReady && cond.Status == corev1.ConditionTrue {
			ready = true
		}
	}
	var restarts int32
	for _, cs := range p.Status.ContainerStatuses {
		restarts += cs.RestartCount
	}
	return PodSummary{
		Name:      p.Name,
		Namespace: p.Namespace,
		Phase:     p.Status.Phase,
		Ready:     ready,
		Restarts:  restarts,
	}
}
