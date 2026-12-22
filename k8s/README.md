# Deploy the Telemetry Load Lab to Kubernetes

Run these commands from `/root/gitops/telemetry-load-lab` on Debian.

## Build and load the image

The manifest uses one shared image. Each deployment sets `ROLE` to `generator`,
`gateway`, or `worker`. The Dockerfile also provides standalone build targets
for the three roles. Use these when you want separate image tags:

```sh
docker build --target generator -t telemetry-lab-generator:local .
docker build --target gateway -t telemetry-lab-gateway:local .
docker build --target worker -t telemetry-lab-worker:local .
```

For Minikube, build and load the shared image:

```sh
docker build -t telemetry-load-lab:fractional-errors .
minikube image load telemetry-load-lab:fractional-errors
```

For another cluster, tag and push the shared image to the registry your nodes
can access. Use the base `kubectl apply -k k8s` after setting `images.newName` and `images.newTag` in
`k8s/kustomization.yaml` to that repository and tag.

## Deploy

```sh
kubectl apply -k k8s-minikube
kubectl -n telemetry-lab get deployments,pods,services
```

The base includes the three workload deployments, an OpenTelemetry Collector,
Loki, and Jaeger. The Collector sends traces to Jaeger, logs to Loki, and serves
Prometheus metrics on the internal `collector:9464` Service. Loki uses a
temporary volume and Jaeger stores traces in memory.

For the VM's kube-prometheus-stack release named `prometheus` in the
`monitoring` namespace, apply the discovery and Grafana provisioning resources:

```sh
kubectl apply -f k8s/monitoring
```

This adds the Prometheus ServiceMonitor, Grafana's **Telemetry Load Lab**
dashboard, and its three data sources. If your Prometheus release or namespace
differs, adjust the ServiceMonitor's namespace and release label and the
Prometheus URL in `k8s/monitoring/grafana.yaml`. Grafana needs its dashboard and
datasource sidecars configured to watch that namespace. A Prometheus instance
without the Operator can use `collector.telemetry-lab.svc.cluster.local:9464`
as a scrape target from inside the cluster.

## Control load

On the VM, leave this port-forward running:

```sh
kubectl -n telemetry-lab port-forward svc/generator 28080:8080
```

In another terminal on the VM, run a timed exercise or pause the workload:

```sh
python3 load.py --url http://127.0.0.1:28080/config --rps 50 --error-percent 20 --duration 120
python3 load.py --url http://127.0.0.1:28080/config --rps 0
kubectl -n telemetry-lab scale deployment/worker --replicas=3
```

The port-forward uses 28080 to coexist with the Compose lab on port 18080. The
generator starts at 5 requests per second and resets its workload settings when
its pod is recreated.

See [Inspect gateway metrics with or without the Collector](../README.md#inspect-gateway-metrics-with-or-without-the-collector) for scrape and port-forward examples.
