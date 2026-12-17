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
Minikube. If the image is already loaded, start with `kubectl apply -k k8s`.

```sh
cd /root/gitops/telemetry-load-lab
docker build -t telemetry-load-lab:local .
minikube image load telemetry-load-lab:local
kubectl apply -k k8s
kubectl -n telemetry-lab get pods,svc
```

The manifests deploy the generator, gateway, worker, OpenTelemetry Collector,
Loki, and Jaeger in the `telemetry-lab` namespace. To connect the lab to the
VM's existing kube-prometheus-stack release named `prometheus` in the
`monitoring` namespace, apply the ServiceMonitor and Grafana provisioning files.

```sh
kubectl apply -f k8s/monitoring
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
