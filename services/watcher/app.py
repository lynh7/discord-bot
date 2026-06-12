import json
import logging
import os
import threading
import time
from collections import defaultdict
from dataclasses import asdict, dataclass
from datetime import datetime, timezone
from pathlib import Path
from typing import Dict, List, Optional

import requests
from flask import Flask, jsonify
from kubernetes import client, config
from kubernetes.client import ApiException


def utc_now() -> str:
    return datetime.now(timezone.utc).isoformat()


def parse_csv(value: str) -> List[str]:
    if not value:
        return []
    return [item.strip() for item in value.split(",") if item.strip()]


@dataclass
class Incident:
    incident_id: str
    severity: str
    kind: str
    namespace: str
    name: str
    reason: str
    message: str
    first_seen_at: str
    last_seen_at: str


class ClusterWatcher:
    def __init__(self) -> None:
        self.port = int(os.getenv("WATCHER_PORT", "8080"))
        self.cluster_name = os.getenv("WATCHER_CLUSTER_NAME", "cluster")
        self.namespace_allowlist = set(parse_csv(os.getenv("WATCHER_NAMESPACE_ALLOWLIST", "")))
        self.restart_threshold = int(os.getenv("WATCHER_RESTART_THRESHOLD", "3"))
        self.scan_interval = int(os.getenv("WATCHER_SCAN_INTERVAL_SECONDS", "60"))
        self.discord_webhook_url = os.getenv("DISCORD_WEBHOOK_URL", "")
        self.heartbeat_interval = int(os.getenv("DISCORD_HEARTBEAT_INTERVAL_SECONDS", "1800"))
        self.alert_dedup_seconds = int(os.getenv("DISCORD_ALERT_DEDUP_SECONDS", "900"))
        self.state_path = Path("/data/watcher-state.json")
        self._state_lock = threading.Lock()
        self._state: Dict[str, object] = {
            "cluster": self.cluster_name,
            "updated_at": utc_now(),
            "summary": {},
            "incidents": [],
            "namespaces": {},
            "kubernetes_connected": False,
        }
        self._last_alert_sent: Dict[str, float] = {}
        self._last_heartbeat_sent = 0.0
        self._load_kubernetes()

    def _load_kubernetes(self) -> None:
        kubeconfig_path = os.getenv("WATCHER_KUBECONFIG_PATH", "").strip()
        try:
            if kubeconfig_path:
                config.load_kube_config(config_file=kubeconfig_path)
            else:
                config.load_incluster_config()
            self.core_api = client.CoreV1Api()
            self.apps_api = client.AppsV1Api()
            self.batch_api = client.BatchV1Api()
            self.networking_api = client.NetworkingV1Api()
            self.events_api = client.EventsV1Api()
            self.metrics_api = client.CustomObjectsApi()
            self.kubernetes_connected = True
        except Exception as exc:
            logging.warning("Kubernetes config unavailable: %s", exc)
            self.core_api = None
            self.apps_api = None
            self.batch_api = None
            self.networking_api = None
            self.events_api = None
            self.metrics_api = None
            self.kubernetes_connected = False

    def _namespace_allowed(self, namespace: Optional[str]) -> bool:
        if not namespace:
            return True
        if not self.namespace_allowlist:
            return True
        return namespace in self.namespace_allowlist

    def _persist_state(self) -> None:
        self.state_path.parent.mkdir(parents=True, exist_ok=True)
        self.state_path.write_text(json.dumps(self._state, indent=2), encoding="utf-8")

    def _post_discord(self, content: str) -> None:
        if not self.discord_webhook_url:
            return
        try:
            requests.post(
                self.discord_webhook_url,
                json={"content": content[:1900]},
                timeout=10,
            ).raise_for_status()
        except requests.RequestException as exc:
            logging.warning("Discord webhook failed: %s", exc)

    def _send_heartbeat_if_due(self, summary: Dict[str, object]) -> None:
        now = time.time()
        if now - self._last_heartbeat_sent < self.heartbeat_interval:
            return
        message = (
            f"[{self.cluster_name}] heartbeat\n"
            f"nodes ready: {summary['nodes_ready']}/{summary['nodes_total']}\n"
            f"pods: {summary['pods_total']} total, {summary['pods_unhealthy']} unhealthy\n"
            f"incidents: {summary['incidents_open']}"
        )
        self._post_discord(message)
        self._last_heartbeat_sent = now

    def _send_incident_alerts(self, incidents: List[Incident]) -> None:
        now = time.time()
        for incident in incidents:
            last_sent = self._last_alert_sent.get(incident.incident_id, 0.0)
            if now - last_sent < self.alert_dedup_seconds:
                continue
            self._post_discord(
                f"[{self.cluster_name}] {incident.severity} {incident.kind} "
                f"{incident.namespace}/{incident.name}: {incident.reason} - {incident.message}"
            )
            self._last_alert_sent[incident.incident_id] = now

    def _build_mock_state(self) -> Dict[str, object]:
        return {
            "cluster": self.cluster_name,
            "updated_at": utc_now(),
            "summary": {
                "nodes_total": 0,
                "nodes_ready": 0,
                "pods_total": 0,
                "pods_unhealthy": 0,
                "incidents_open": 0,
                "kubernetes_connected": False,
            },
            "incidents": [],
            "namespaces": {},
            "kubernetes_connected": False,
        }

    def _collect_nodes(self) -> Dict[str, int]:
        nodes_total = 0
        nodes_ready = 0
        node_not_ready_incidents: List[Incident] = []
        if not self.core_api:
            return {
                "nodes_total": 0,
                "nodes_ready": 0,
                "node_incidents": node_not_ready_incidents,
            }

        for node in self.core_api.list_node().items:
            nodes_total += 1
            ready = False
            for condition in node.status.conditions or []:
                if condition.type == "Ready" and condition.status == "True":
                    ready = True
                    break
            if ready:
                nodes_ready += 1
            else:
                node_not_ready_incidents.append(
                    Incident(
                        incident_id=f"node-not-ready:{node.metadata.name}",
                        severity="critical",
                        kind="node",
                        namespace="-",
                        name=node.metadata.name,
                        reason="NodeNotReady",
                        message="Node reports Ready=False or condition missing",
                        first_seen_at=utc_now(),
                        last_seen_at=utc_now(),
                    )
                )

        return {
            "nodes_total": nodes_total,
            "nodes_ready": nodes_ready,
            "node_incidents": node_not_ready_incidents,
        }

    def _collect_pods(self) -> Dict[str, object]:
        namespaces: Dict[str, Dict[str, int]] = defaultdict(lambda: {
            "pods_total": 0,
            "pods_unhealthy": 0,
            "restarting_pods": 0,
        })
        incidents: List[Incident] = []
        pods_total = 0
        pods_unhealthy = 0

        if not self.core_api:
            return {
                "pods_total": pods_total,
                "pods_unhealthy": pods_unhealthy,
                "namespaces": namespaces,
                "incidents": incidents,
            }

        for pod in self.core_api.list_pod_for_all_namespaces(watch=False).items:
            namespace = pod.metadata.namespace
            if not self._namespace_allowed(namespace):
                continue

            pods_total += 1
            namespaces[namespace]["pods_total"] += 1
            phase = pod.status.phase or "Unknown"
            container_statuses = pod.status.container_statuses or []

            if phase not in {"Running", "Succeeded"}:
                pods_unhealthy += 1
                namespaces[namespace]["pods_unhealthy"] += 1
                incidents.append(
                    Incident(
                        incident_id=f"pod-phase:{namespace}:{pod.metadata.name}:{phase}",
                        severity="warning",
                        kind="pod",
                        namespace=namespace,
                        name=pod.metadata.name,
                        reason="PodPhase",
                        message=f"Pod phase is {phase}",
                        first_seen_at=utc_now(),
                        last_seen_at=utc_now(),
                    )
                )

            restart_count = sum(status.restart_count for status in container_statuses)
            if restart_count >= self.restart_threshold:
                namespaces[namespace]["restarting_pods"] += 1
                incidents.append(
                    Incident(
                        incident_id=f"pod-restarts:{namespace}:{pod.metadata.name}",
                        severity="warning",
                        kind="pod",
                        namespace=namespace,
                        name=pod.metadata.name,
                        reason="HighRestartCount",
                        message=f"Restart count {restart_count} >= threshold {self.restart_threshold}",
                        first_seen_at=utc_now(),
                        last_seen_at=utc_now(),
                    )
                )

            for status in container_statuses:
                waiting = getattr(status.state, "waiting", None)
                if waiting and waiting.reason == "CrashLoopBackOff":
                    incidents.append(
                        Incident(
                            incident_id=f"crashloop:{namespace}:{pod.metadata.name}:{status.name}",
                            severity="critical",
                            kind="container",
                            namespace=namespace,
                            name=f"{pod.metadata.name}/{status.name}",
                            reason="CrashLoopBackOff",
                            message=waiting.message or "Container in CrashLoopBackOff",
                            first_seen_at=utc_now(),
                            last_seen_at=utc_now(),
                        )
                    )

        return {
            "pods_total": pods_total,
            "pods_unhealthy": pods_unhealthy,
            "namespaces": namespaces,
            "incidents": incidents,
        }

    def refresh(self) -> None:
        if not self.kubernetes_connected:
            new_state = self._build_mock_state()
        else:
            nodes = self._collect_nodes()
            pods = self._collect_pods()
            incidents = nodes["node_incidents"] + pods["incidents"]
            namespaces = dict(sorted(pods["namespaces"].items()))
            summary = {
                "nodes_total": nodes["nodes_total"],
                "nodes_ready": nodes["nodes_ready"],
                "pods_total": pods["pods_total"],
                "pods_unhealthy": pods["pods_unhealthy"],
                "incidents_open": len(incidents),
                "kubernetes_connected": True,
            }
            new_state = {
                "cluster": self.cluster_name,
                "updated_at": utc_now(),
                "summary": summary,
                "incidents": [asdict(incident) for incident in incidents],
                "namespaces": namespaces,
                "kubernetes_connected": True,
            }
            self._send_heartbeat_if_due(summary)
            self._send_incident_alerts(incidents)

        with self._state_lock:
            self._state = new_state
            self._persist_state()

    def run_forever(self) -> None:
        while True:
            try:
                self.refresh()
            except ApiException as exc:
                logging.exception("Kubernetes API error: %s", exc)
            except Exception as exc:
                logging.exception("Watcher refresh failed: %s", exc)
            time.sleep(self.scan_interval)

    def get_state(self) -> Dict[str, object]:
        with self._state_lock:
            return self._state


app = Flask(__name__)
watcher = ClusterWatcher()


@app.get("/healthz")
def healthz():
    return jsonify({
        "ok": True,
        "cluster": watcher.cluster_name,
        "updated_at": watcher.get_state().get("updated_at"),
        "kubernetes_connected": watcher.get_state().get("kubernetes_connected", False),
    })


@app.get("/summary")
def summary():
    state = watcher.get_state()
    return jsonify({
        "cluster": state["cluster"],
        "updated_at": state["updated_at"],
        "summary": state["summary"],
    })


@app.get("/incidents")
def incidents():
    state = watcher.get_state()
    return jsonify({
        "cluster": state["cluster"],
        "updated_at": state["updated_at"],
        "incidents": state["incidents"],
    })


@app.get("/namespaces/<namespace>")
def namespace(namespace: str):
    state = watcher.get_state()
    return jsonify({
        "cluster": state["cluster"],
        "updated_at": state["updated_at"],
        "namespace": namespace,
        "health": state["namespaces"].get(namespace, {}),
    })


def main() -> None:
    logging.basicConfig(level=os.getenv("WATCHER_LOG_LEVEL", "INFO"))
    watcher.refresh()
    thread = threading.Thread(target=watcher.run_forever, daemon=True)
    thread.start()
    app.run(host="0.0.0.0", port=watcher.port)


if __name__ == "__main__":
    main()
