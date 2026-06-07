package metrics

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"time"
)

// Client queries VictoriaMetrics (Prometheus-compatible /api/v1/query).
type Client struct {
	base       string
	httpClient *http.Client
}

func NewVictoriaMetricsClient(baseURL string) *Client {
	return &Client{
		base:       baseURL,
		httpClient: &http.Client{Timeout: 15 * time.Second},
	}
}

type queryResult struct {
	Status string `json:"status"`
	Data   struct {
		ResultType string `json:"resultType"`
		Result     []struct {
			Metric map[string]string `json:"metric"`
			Value  [2]interface{}    `json:"value"`
		} `json:"result"`
	} `json:"data"`
}

func (c *Client) query(ctx context.Context, promql string) (*queryResult, error) {
	u := fmt.Sprintf("%s/api/v1/query?query=%s", c.base, url.QueryEscape(promql))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var result queryResult
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, err
	}
	if result.Status != "success" {
		return nil, fmt.Errorf("query failed: status=%s", result.Status)
	}
	return &result, nil
}

func firstFloat(r *queryResult) (float64, error) {
	if len(r.Data.Result) == 0 {
		return 0, nil
	}
	s, ok := r.Data.Result[0].Value[1].(string)
	if !ok {
		return 0, fmt.Errorf("unexpected value type")
	}
	return strconv.ParseFloat(s, 64)
}

// ClusterMetrics holds all aggregated metric values.
type ClusterMetrics struct {
	CPUUsagePct    float64
	MemUsagePct    float64
	DiskUsagePct   float64
	NodeTemps      map[string]float64 // node -> °C
	Top5CPU        []PodResource
	Top5Mem        []PodResource
	CertExpiries   []CertExpiry
}

type PodResource struct {
	Namespace string
	Pod       string
	Value     float64 // cores or bytes
}

type CertExpiry struct {
	Name      string
	Namespace string
	DaysLeft  float64
}

func (c *Client) GetClusterMetrics(ctx context.Context) (*ClusterMetrics, error) {
	m := &ClusterMetrics{
		NodeTemps: map[string]float64{},
	}
	var err error

	// CPU usage cluster-wide
	if r, e := c.query(ctx, `100 - (avg(rate(node_cpu_seconds_total{mode="idle"}[5m])) * 100)`); e == nil {
		m.CPUUsagePct, _ = firstFloat(r)
	}

	// Memory usage
	if r, e := c.query(ctx, `(1 - (node_memory_MemAvailable_bytes / node_memory_MemTotal_bytes)) * 100`); e == nil {
		m.MemUsagePct, _ = firstFloat(r)
	}

	// Disk usage (root filesystem)
	if r, e := c.query(ctx, `(1 - (node_filesystem_avail_bytes{mountpoint="/"} / node_filesystem_size_bytes{mountpoint="/"})) * 100`); e == nil {
		m.DiskUsagePct, _ = firstFloat(r)
	}

	// Node temperatures (via node_hwmon_temp_celsius or node_thermal_zone_temp)
	if r, e := c.query(ctx, `avg by (instance) (node_hwmon_temp_celsius{chip=~".*coretemp.*",sensor="temp1"})`); e == nil {
		for _, res := range r.Data.Result {
			node := res.Metric["instance"]
			if v, ok := res.Value[1].(string); ok {
				f, _ := strconv.ParseFloat(v, 64)
				m.NodeTemps[node] = f
			}
		}
	}

	// Top 5 CPU consumers (pods)
	if r, e := c.query(ctx, `topk(5, sum by (namespace, pod) (rate(container_cpu_usage_seconds_total{container!=""}[5m])))`); e == nil {
		for _, res := range r.Data.Result {
			v, _ := strconv.ParseFloat(res.Value[1].(string), 64)
			m.Top5CPU = append(m.Top5CPU, PodResource{
				Namespace: res.Metric["namespace"],
				Pod:       res.Metric["pod"],
				Value:     v,
			})
		}
		sort.Slice(m.Top5CPU, func(i, j int) bool { return m.Top5CPU[i].Value > m.Top5CPU[j].Value })
	}

	// Top 5 memory consumers (pods)
	if r, e := c.query(ctx, `topk(5, sum by (namespace, pod) (container_memory_working_set_bytes{container!=""}))`); e == nil {
		for _, res := range r.Data.Result {
			v, _ := strconv.ParseFloat(res.Value[1].(string), 64)
			m.Top5Mem = append(m.Top5Mem, PodResource{
				Namespace: res.Metric["namespace"],
				Pod:       res.Metric["pod"],
				Value:     v,
			})
			sort.Slice(m.Top5Mem, func(i, j int) bool { return m.Top5Mem[i].Value > m.Top5Mem[j].Value })
		}
	}

	// Certificate expiry (cert-manager Certificates via kube_certificate_expiry or x509_cert_expiry)
	if r, e := c.query(ctx, `(x509_cert_expiry - time()) / 86400`); e == nil {
		for _, res := range r.Data.Result {
			v, _ := strconv.ParseFloat(res.Value[1].(string), 64)
			m.CertExpiries = append(m.CertExpiries, CertExpiry{
				Name:      res.Metric["issuer_cn"],
				Namespace: res.Metric["namespace"],
				DaysLeft:  v,
			})
		}
		sort.Slice(m.CertExpiries, func(i, j int) bool { return m.CertExpiries[i].DaysLeft < m.CertExpiries[j].DaysLeft })
	}

	_ = err
	return m, nil
}
