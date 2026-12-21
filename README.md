# Telemetry Load Lab

Run an isolated, three-service workload on the Debian VM. The generator starts a
trace for each request and calls the gateway, which calls the worker. The worker
adds configurable latency and failures. Each service records request counts,
latency, and in-flight requests with OpenTelemetry, and sends structured logs
with trace context. The Collector exposes metrics to Prometheus, exports logs
to Loki, and sends traces to Jaeger.

```sh
cd /root/gitops/telemetry-load-lab
docker compose build generator
docker compose up -d
docker compose ps
```

## Workload roles

The default deployment uses one Docker image for three independently controlled
services. Each service gets a different `ROLE` and handles one step of
`generator → gateway → worker`.

| Role | What it does | What happens when it stops |
| --- | --- | --- |
| `generator` | Starts a trace for each synthetic request and calls the gateway at the configured rate. | Automatic traffic stops. |
| `gateway` | Receives requests from the generator and forwards them to the worker. | A running generator records upstream failures. |
| `worker` | Adds the configured delay and returns successful responses or injected failures. | A running gateway returns `502 Bad Gateway` for requests it cannot forward. |

### Enable or disable a role in Docker Compose

Run one command for the role you want to control from the lab directory on the VM.

| Role | Disable | Enable |
| --- | --- | --- |
| `generator` | `docker compose stop generator` | `docker compose start generator` |
| `gateway` | `docker compose stop gateway` | `docker compose start gateway` |
| `worker` | `docker compose stop worker` | `docker compose start worker` |

If a role's container has yet to be created, use `docker compose up -d --no-deps worker`
with the desired role name. Start it this way when its required services are
already available.

### Enable or disable a role in Kubernetes

Scale the deployment to zero to disable it, or restore one replica to enable it.

| Role | Disable | Enable |
| --- | --- | --- |
| `generator` | `kubectl -n telemetry-lab scale deployment/generator --replicas=0` | `kubectl -n telemetry-lab scale deployment/generator --replicas=1` |
| `gateway` | `kubectl -n telemetry-lab scale deployment/gateway --replicas=0` | `kubectl -n telemetry-lab scale deployment/gateway --replicas=1` |
| `worker` | `kubectl -n telemetry-lab scale deployment/worker --replicas=0` | `kubectl -n telemetry-lab scale deployment/worker --replicas=1` |

In Kubernetes, the Go `generator` runs inside the `generator` pod and sends
**5 requests per second** by default. Run `load.py` outside the cluster to read
or update the generator's settings through its port-forward. The generator
sends the traffic and continues running after `load.py` exits. A timed command
restores the prior settings when its duration ends.

To pause traffic while keeping the generator available, set its rate to zero
with `python3 load.py --rps 0`. Set `--rps 5` to resume the default rate. For
Kubernetes, use the generator port-forward below and add
`--url http://127.0.0.1:28080/config` to the command.

## Access from your workstation

```sh
ssh -N -L 13000:127.0.0.1:13000 -L 19090:127.0.0.1:19090 -L 18080:127.0.0.1:18080 root@debian
```

- Grafana runs at `http://127.0.0.1:13000/d/telemetry-load-lab`. Sign in as
  `admin` with the password in `/root/gitops/telemetry-load-lab/.env` on the VM.
- Prometheus runs at `http://127.0.0.1:19090`. The Collector exposes scrape
  samples at `127.0.0.1:19464/metrics` on the VM.
- The generator control API is at `http://127.0.0.1:18080/config`. Use a GET to
  read its settings and a PUT with all fields to replace them.

## Load exercises

Run these commands on the VM from the lab directory. A timed run restores the
previous workload, including on Ctrl+C. The generator starts at 5 requests per
second. Configuration changes take effect without a container restart.

```sh
# Read the current settings.
python3 load.py

# More traffic for two minutes.
python3 load.py --rps 50 --duration 120

# Increase the failure rate and watch Grafana and Loki.
python3 load.py --rps 20 --error-percent 40 --duration 90

# Slow requests and saturation. Watch the in-flight and skipped-request panels.
python3 load.py --rps 200 --min-delay-ms 600 --max-delay-ms 1000 --duration 60

# Pause request generation.
python3 load.py --rps 0
```

The requested rate is capped at 500 requests per second, with at most 64
in-flight requests. When all 64 slots are busy, the generator records skipped
schedules. `--log-every 10` logs about one in ten successful requests, while
failed requests continue to be logged. You can also run
`docker compose up -d --scale worker=3` to practice monitoring multiple
instances. Set `TRACE_SAMPLE_RATIO` in `.env` and recreate the app containers to
change the trace volume independently of metrics and logs.

In Grafana Explore, choose **Lab Loki** and query
`{service_namespace="telemetry-lab"} |= "synthetic request failed"`. Use a log's
trace ID with the **Lab Jaeger** datasource to find the same request across all
three services. Graph `sum by (service_name) (rate(lab_requests_total[1m]))`
in Prometheus to compare request rates.

To use an existing Prometheus on the VM, add a scrape target for
`127.0.0.1:19464`. Alternatively, set `OTEL_TARGET` in `.env` to an OTLP/HTTP
Collector reachable from the lab containers, then recreate the app containers.
Your Collector needs pipelines for metrics, logs, and traces.

Use `docker compose stop` to stop the lab while keeping metrics, logs, and
Grafana data. Jaeger's in-memory traces are cleared on restart.

## Deploy to Kubernetes

From the lab directory on the Debian VM, build and load the shared image into
Minikube. If the image is already loaded, start with `kubectl apply -k k8s-minikube`.

```sh
cd /root/gitops/telemetry-load-lab
docker build -t telemetry-load-lab:metrics .
minikube image load telemetry-load-lab:metrics
kubectl apply -k k8s-minikube
kubectl -n telemetry-lab get pods,svc
```

The manifests deploy the generator, gateway, worker, OpenTelemetry Collector,
Loki, and Jaeger in the `telemetry-lab` namespace. To connect the lab to the
VM's existing kube-prometheus-stack release named `prometheus` in the
`monitoring` namespace, apply the ServiceMonitor and Grafana provisioning files.

```sh
kubectl apply -f k8s/monitoring
```

### What runs in `k8s/backends.yaml`

This file defines the Deployments and internal Services that receive and store
telemetry from the workload.

| Component | Role in the telemetry pipeline |
| --- | --- |
| OpenTelemetry Collector | Receives metrics, logs, and traces from the three services over OTLP/HTTP on port `4318`. It exposes Prometheus metrics on `collector:9464/metrics`, exports logs to Loki, and exports traces to Jaeger. |
| Loki | Stores structured logs on a temporary pod volume and serves log queries for Grafana. |
| Jaeger | Keeps traces in memory and lets Grafana look up a request across all three services by trace ID. |

`k8s/workloads.yaml` defines the generator, gateway, and worker.
`k8s/monitoring/` connects the lab to the existing Prometheus and Grafana stack.
Loki data is lost when its pod is removed, and Jaeger's traces are lost when
Jaeger restarts.

### Where to collect metrics, logs, and traces in Kubernetes

The generator, gateway, and worker each emit OpenTelemetry data. They send it
to the `collector` Service in the `telemetry-lab` namespace. Use these
endpoints when connecting your monitoring stack:

| Signal | Which service to use | How to find the workload data |
| --- | --- | --- |
| Metrics | Prometheus scrapes the Collector at `collector.telemetry-lab.svc.cluster.local:9464/metrics`. The lab's ServiceMonitor discovers that Service using its `metrics` port. | Query `sum by (service_name) (rate(lab_requests_total[1m]))`. The service names are `lab-generator`, `lab-gateway`, and `lab-worker`. |
| Logs | The Collector forwards logs to Loki. In Grafana, query the Loki datasource at `http://loki.telemetry-lab.svc.cluster.local:3100`. | Use `{service_namespace="telemetry-lab"}` for the whole lab, or add `service_name="lab-worker"` to the selector for just the worker. |
| Traces | The Collector forwards traces to Jaeger. In Grafana, use the Jaeger datasource at `http://jaeger.telemetry-lab.svc.cluster.local:16686`. | Copy a log's `trace_id` to look up the same request across all three services. |

For a quick look at container stdout without using Grafana, run
`kubectl -n telemetry-lab logs deployment/generator`. Substitute `gateway`
or `worker` to view that role's logs.

### Inspect gateway metrics with or without the Collector

Older lab images exposed the gateway's application routes and sent metrics
over OTLP/HTTP to the Collector. The Collector was the scrape endpoint, so
requests to `gateway:8080/metrics` returned 404. Updated images keep that OTLP
pipeline and also expose `GET /metrics` on port `8080` in the generator,
gateway, and worker. Logs and traces still go to their backends through the
Collector.

To see the Collector's copy of gateway metrics, start this port-forward on the
VM:

```sh
kubectl -n telemetry-lab port-forward svc/collector 19464:9464
```

From another terminal, filter the output by the gateway's service label:

```sh
curl -fsS http://127.0.0.1:19464/metrics | grep 'service_name="lab-gateway"'
```

To inspect the gateway directly, forward its application port and scrape it.
Use the same commands with `svc/generator` or `svc/worker` to inspect those
services.

```sh
# Terminal 1
kubectl -n telemetry-lab port-forward svc/gateway 18081:8080

# Terminal 2
curl -fsS http://127.0.0.1:18081/metrics | grep 'service_name="lab-gateway"'
```

In Docker Compose, rebuild and recreate the workload containers to use the new
endpoint. The generator's published port exposes it at
`http://127.0.0.1:18080/metrics`. Gateway and worker expose port `8080` within
the Compose network, so scrape them at `http://gateway:8080/metrics` and
`http://worker:8080/metrics` from inside that network.

Keep one scrape path per workload for dashboards, or filter by
`telemetry_path` to avoid counting the same requests twice. For gateway
requests, `lab_requests_total{service_name="lab-gateway",telemetry_path="direct"}`
selects the direct scrape, and
`lab_requests_total{service_name="lab-gateway",telemetry_path!="direct"}`
selects the Collector scrape.

### Prometheus metric labels

Use `service_name` for the workload that emitted a metric. Prometheus also
adds scrape-target labels such as `job`, which identify the Collector scrape.

| Label | Values or meaning |
| --- | --- |
| `service_name` | `lab-generator`, `lab-gateway`, or `lab-worker`. |
| `service_namespace` | `telemetry-lab`. |
| `service_instance_id` | Identifies the individual container or pod. Use it to compare worker replicas. |
| `operation` | `generate`, `gateway`, or `worker`. Applies to the completed-request counter and latency histogram. |
| `outcome` | `success` or `error`. Applies to the completed-request counter and latency histogram. |
| `telemetry_path` | `direct` on metrics scraped from a workload endpoint. The Collector copy omits this label. |
| `le` | Inclusive upper bound of a latency bucket, in seconds. Applies only to `lab_request_duration_seconds_bucket`. |

### Metrics emitted by each service

These are the lab metrics used in the Grafana dashboard.

| Service | Metrics |
| --- | --- |
| Generator | `lab_requests_total` counts completed attempts to call the gateway. `lab_request_duration_seconds` measures their round-trip latency. `lab_inflight` counts requests currently in progress. `lab_load_skipped_total` counts requests the generator skipped because all 64 concurrency slots were busy. |
| Gateway | `lab_requests_total` counts handled requests. `lab_request_duration_seconds` includes the downstream call to the worker. `lab_inflight` counts requests the gateway is handling. |
| Worker | `lab_requests_total` counts completed work requests. `lab_request_duration_seconds` measures worker processing time, including the configured delay. `lab_inflight` counts work requests currently in progress. |

Prometheus exposes the latency histogram as
`lab_request_duration_seconds_bucket`, `lab_request_duration_seconds_sum`,
and `lab_request_duration_seconds_count`. The in-flight gauge and skipped
counter use the service labels without `operation` or `outcome`. The HTTP
instrumentation also records client metrics for the generator and gateway and
server metrics for the gateway and worker.

### Metric types and PromQL examples

| Metric | Prometheus type | What it measures |
| --- | --- | --- |
| `lab_requests_total` | Counter | Completed requests. The `outcome` label identifies successes and failures. |
| `lab_load_skipped_total` | Counter | Requests the generator skipped when all 64 concurrency slots were busy. |
| `lab_inflight` | Gauge | Requests currently in progress. It rises as requests start and falls as they finish. |
| `lab_request_duration_seconds` | Histogram | Request latency in seconds. Prometheus exposes the `_bucket`, `_sum`, and `_count` series. |

The examples below use Collector metrics to count each request once. To use
direct workload scrapes, replace `telemetry_path!="direct"` with
`telemetry_path="direct"`.

```promql
# Counter: completed requests per second by service
sum by (service_name) (rate(lab_requests_total{telemetry_path!="direct"}[1m]))

# Counter: skipped requests per second from the generator
sum(rate(lab_load_skipped_total{service_name="lab-generator", telemetry_path!="direct"}[1m]))

# Gauge: in-flight requests by service, summed across replicas
sum by (service_name) (lab_inflight{telemetry_path!="direct"})

# Histogram: p95 request latency by service, in seconds
histogram_quantile(
  0.95,
  sum by (service_name, le) (
    rate(lab_request_duration_seconds_bucket{telemetry_path!="direct"}[5m])
  )
)
```

The p95 is the estimated latency at or below which 95% of requests completed
during the query window. Keep `le` in the aggregation so Prometheus can use
the histogram bucket boundaries.

### Successful and failed requests in PromQL

Both queries use the same counter, `lab_requests_total`. The `outcome` label
identifies successful requests as `outcome="success"` and failures as
`outcome="error"`. The lab records HTTP 5xx responses as failures, including
upstream connection failures that become `502 Bad Gateway`.

```promql
# Successful requests per second, by service
sum by (service_name) (rate(lab_requests_total{outcome="success"}[1m]))

# Failed requests per second, by service
sum by (service_name) (rate(lab_requests_total{outcome="error"}[1m]))
```

Failed worker requests per second across all worker replicas:

```promql
sum(rate(lab_requests_total{service_name="lab-worker", outcome="error"}[1m]))
```

Leave this port-forward running in one terminal on the VM.

```sh
kubectl -n telemetry-lab port-forward svc/generator 28080:8080
```

From another terminal in the lab directory, change or pause the load.

```sh
python3 load.py --url http://127.0.0.1:28080/config --rps 50 --error-percent 20 --duration 120
python3 load.py --url http://127.0.0.1:28080/config --rps 0
```

See the [Kubernetes deployment guide](k8s/README.md) for registry-based
deployment, separate Docker targets, and worker scaling.
