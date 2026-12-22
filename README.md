# Telemetry Load Lab

## Lab architecture

![Telemetry Load Lab architecture showing load.py controlling the generator, requests flowing through the gateway and worker, and telemetry flowing through the Collector to Prometheus, Loki, Jaeger, and Grafana.](./docs/lab-architecture.svg)

The diagram shows the default load and failure settings. The generator makes
the requests inside the lab. Use `load.py` to change the settings from the VM.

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

## Configure the workload

The Go generator runs inside the lab. It starts at **5 requests per second**.
Use `load.py` from the VM to read or change its settings over HTTP. The settings
take effect without a restart and reset to their defaults when the generator
container or pod is recreated.

This example targets 50 requests per second:

```json
{
  "rps": 50,
  "error_percent": 5,
  "min_delay_ms": 15,
  "max_delay_ms": 80,
  "log_every": 1
}
```

| Setting | What it controls |
| --- | --- |
| `rps` | Target rate for one generator. Set it to an integer from 0 to 500. Set it to 0 to pause new requests while keeping the generator and its control API available. |
| `error_percent` | Chance that a request reaching the worker returns HTTP 503. Accepts decimals from 0 to 100. At 5, about 1 in 20 worker requests fails over time. |
| `min_delay_ms` | Minimum simulated processing delay at the worker, in milliseconds. |
| `max_delay_ms` | Maximum simulated processing delay at the worker, in milliseconds. The worker picks a random delay in the inclusive range for each request. Use `0 <= min_delay_ms <= max_delay_ms <= 2000`. Set both to the same value for a fixed delay. |
| `log_every` | Samples successful requests independently at each service. Set it to 1 to log every success, 10 to log about one in ten, or 0 to suppress success logs. Failures are always logged. The maximum is 10,000. |

#### How `log_every` samples successful requests

**Failed requests are always logged**, including when `log_every` is 0. If a
single service handles 100 successful requests, expect these log counts:

| Setting | Successful request logs |
| --- | --- |
| `"log_every": 1` | All 100. |
| `"log_every": 10` | About 10, chosen randomly. |
| `"log_every": 0` | Zero. |

The generator, gateway, and worker make this choice independently. With
`log_every: 10`, a successful request can have a gateway log entry and no
worker log entry. Every request still counts in Prometheus metrics, and
trace sampling stays the same.

From the lab directory on the VM, read the current settings with
`python3 load.py` for Docker Compose. To apply the example for two minutes:

```sh
python3 load.py --rps 50 --error-percent 5 --min-delay-ms 15 --max-delay-ms 80 --log-every 1 --duration 120
```

For Kubernetes, run `kubectl -n telemetry-lab port-forward svc/generator 28080:8080`
in a separate terminal on the VM and add `--url http://127.0.0.1:28080/config`
to the `load.py` command. The script keeps settings you omit. When you omit
`--duration`, the new settings stay active until you change them or the
generator restarts. If you call the API directly, use `GET /config` to read
settings or `PUT /config` with the full JSON object to replace them.

The script prints the VM's local time with its UTC offset after the generator
accepts new settings. A timed run prints a second timestamp after the generator
confirms that it restored the settings from before the run.

### Simulate a high availability target

Set `error_percent` to `100 - target availability`. These rates are the
expected availability for requests reaching the worker. Actual results
vary over short windows. Upstream connection failures can lower end-to-end
availability.

| Expected simulated availability | `--error-percent` | Average injected failures |
| --- | --- | --- |
| 99.9% | `0.1` | 1 per 1,000 worker requests |
| 99.99% | `0.01` | 1 per 10,000 worker requests |
| 99.999% | `0.001` | 1 per 100,000 worker requests |

With the Kubernetes generator port-forward running, simulate 99.9%
availability for one hour and then restore the previous settings:

```sh
python3 load.py --url http://127.0.0.1:28080/config --error-percent 0.1 --duration 3600
```

Measure the worker's success ratio over a window with enough traffic.
Use the same window as the exercise and one scrape path to avoid
double-counting.

```promql
100 * sum(increase(lab_requests_total{service_name="lab-worker", outcome="success", telemetry_path!="direct"}[1h]))
    / sum(increase(lab_requests_total{service_name="lab-worker", telemetry_path!="direct"}[1h]))
```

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

Use the [request walkthrough](#follow-one-request-in-grafana) to match a log
to its trace. Graph `sum by (service_name) (rate(lab_requests_total[1m]))`
in Prometheus to compare request rates.

To use an existing Prometheus on the VM, add a scrape target for
`127.0.0.1:19464`. Alternatively, set `OTEL_TARGET` in `.env` to an OTLP/HTTP
Collector reachable from the lab containers, then recreate the app containers.
Your Collector needs pipelines for metrics, logs, and traces.

Use `docker compose stop` to stop the lab while keeping metrics, logs, and
Grafana data. Jaeger's in-memory traces are cleared on restart.

## Follow one request in Grafana

The walkthrough needs a running generator, Loki, and Jaeger. The Compose lab
includes both backends and provisions **Lab Loki** and **Lab Jaeger**. From the
lab directory, start it with `docker compose up -d` when you're ready to run
the exercise, and use the Grafana SSH tunnel above. For Kubernetes, the
current `k8s/backends.yaml` has the Loki and Jaeger resources commented out.
Enable those backends and apply `k8s/monitoring/grafana.yaml` after both
services are running to use the Kubernetes Grafana instance.

1. **Generate a small amount of traffic.** Keep `log_every=1` so each successful
   request produces a log at each hop. This Compose example runs for two
   minutes and restores the previous settings. For Kubernetes, forward the
   generator's port and add `--url http://127.0.0.1:28080/config`.

   ```sh
   python3 load.py --rps 5 --log-every 1 --duration 120
   ```

2. **Find a generator log.** In Grafana, open **Explore** and choose
   **Lab Loki**. Set the time range to **Last 5 minutes**. In the LogQL editor,
   run the query below, expand a recent row, and copy its `trace_id`. Use
   **View linked trace** if Grafana shows it on the expanded row.

   ```logql
   {service_namespace="telemetry-lab", service_name="lab-generator"}
   ```

3. **Find the same ID across all three services.** Run this query in Loki
   using the trace ID you copied. Look for `lab-generator`, `lab-gateway`,
   and `lab-worker` in the results. Compare their `duration_ms` and
   `http_status_code` fields.

   ```logql
   {service_namespace="telemetry-lab"} | trace_id="PASTE_TRACE_ID_HERE"
   ```

4. **Open the trace waterfall.** In a second Explore pane, select
   **Lab Jaeger**, choose **TraceID** as the query type, paste the same ID,
   and run the query. Expand the generator's `generate request` span to
   follow its HTTP client call to the gateway's `POST /work` server span
   and the gateway's HTTP client call to the worker's `POST /work` server
   span. Click a span to inspect its duration, status, and attributes.
   [Grafana’s Jaeger query guide](https://grafana.com/docs/grafana/latest/datasources/jaeger/query-editor/#query-by-trace-id)

   ```text
   lab-generator  generate request
   └─ lab-generator  HTTP client POST
      └─ lab-gateway  POST /work
         └─ lab-gateway  HTTP client POST
            └─ lab-worker  POST /work
   ```

Loki rows may arrive out of order because the services export logs
independently. Use Jaeger's parent and child spans to follow the request order.
If a log's trace is missing, try a newer request after a few seconds. To
record every trace during the exercise, use `TRACE_SAMPLE_RATIO=1`. Jaeger
keeps traces in memory, so use a recent request after a restart.

## Interpret the lab data

- **Traffic and saturation.** Compare the configured `rps` with the
  generator's completed request rate from `lab_requests_total`. The generator
  can have 64 requests in flight. If the in-flight gauge stays near 64 and
  `lab_load_skipped_total` rises, the generator is skipping scheduled work and
  completed throughput can fall below the target. Skipped work has no HTTP
  response and is counted separately from failures.
- **Failures.** At an observed worker rate of 50 requests per second and
  `error_percent=5`, expect roughly 2.5 injected worker failures per second over
  time. The count varies across short windows. A worker's `503` can be seen
  at the gateway and generator as well. A `502` indicates an upstream call
  failed. Group by `service_name` to track failures at each hop separately.
- **Latency.** Compare worker p95 with gateway and generator p95. The delay
  you configure belongs to the worker. The caller-side measurements also
  include network and downstream time. The histogram reports seconds, so
  `0.08` on a p95 query means 80 ms.
- **Logs and traces.** Set `log_every=1` to see every success while testing and
  use a higher value to reduce log volume. Filter by service and `trace_id`
  in Loki, then use that ID in Jaeger to follow the request. Trace sampling
  can leave some log IDs without a stored trace.
- **Scrape paths and query windows.** Select the Collector or the direct scrape
  when querying a workload. If both are active, use the `telemetry_path`
  filters shown below. Give the dashboard several scrapes to show a change,
  and use a range that covers the exercise. Earlier traffic can influence a
  rolling rate or p95 until it leaves that range.

## Deploy to Kubernetes

From the lab directory on the Debian VM, build and load the shared image into
Minikube. If the image is already loaded, start with `kubectl apply -k k8s-minikube`.

```sh
cd /root/gitops/telemetry-load-lab
docker build -t telemetry-load-lab:fractional-errors .
minikube image load telemetry-load-lab:fractional-errors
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

### Troubleshoot missing worker metrics in Grafana

The worker exposes `GET /metrics` on port `8080` and also sends metrics to
the OpenTelemetry Collector. Prometheus was already collecting the worker's
metrics through the Collector. The original direct scrape ServiceMonitor
selected only the gateway, so Grafana queries filtered to
`telemetry_path="direct"` or `job="worker"` returned no worker data.

The `workload-monitor` ServiceMonitor in `k8s/gateway-service-monitor.yaml`
now selects both `gateway` and `worker` Services with the
`app.kubernetes.io/part-of: telemetry-load-lab` label. It scrapes `/metrics`
on each Service's named `http` port every five seconds. The Collector scrape
remains available as a separate source.

In **Grafana → Explore**, select the **Prometheus** datasource and run:

```promql
sum by (outcome) (
  rate(lab_requests_total{service_name="lab-worker", telemetry_path="direct"}[2m])
)
```

This shows worker success and error rates from the direct scrape. To use the
Collector copy, replace `telemetry_path="direct"` with
`telemetry_path!="direct"`. Select one scrape path per query so each request
counts once. In Prometheus **Status → Targets**, the worker target under
`serviceMonitor/telemetry-lab/workload-monitor/0` should be `UP`.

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
