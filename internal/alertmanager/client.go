package alertmanager

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"
)

// Client fetches active alerts from Alertmanager.
type Client struct {
	base       string
	httpClient *http.Client
}

func NewClient(baseURL string) *Client {
	return &Client{
		base:       baseURL,
		httpClient: &http.Client{Timeout: 10 * time.Second},
	}
}

// Alert represents a single Alertmanager alert.
type Alert struct {
	Labels      map[string]string `json:"labels"`
	Annotations map[string]string `json:"annotations"`
	State       string            `json:"state"` // firing | pending | resolved
	StartsAt    time.Time         `json:"startsAt"`
	EndsAt      time.Time         `json:"endsAt"`
}

func (a Alert) Name() string      { return a.Labels["alertname"] }
func (a Alert) Severity() string  { return a.Labels["severity"] }
func (a Alert) Summary() string   { return a.Annotations["summary"] }
func (a Alert) Namespace() string { return a.Labels["namespace"] }

// GetFiringAlerts returns all currently firing alerts.
func (c *Client) GetFiringAlerts(ctx context.Context) ([]Alert, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base+"/api/v2/alerts?filter=state=firing", nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("alertmanager unreachable: %w", err)
	}
	defer resp.Body.Close()

	var alerts []Alert
	if err := json.NewDecoder(resp.Body).Decode(&alerts); err != nil {
		return nil, err
	}
	return alerts, nil
}
