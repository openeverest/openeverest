# OpenEverest Grafana dashboard

## Resource inventory

[`openeverest-resource-inventory.json`](openeverest-resource-inventory.json)
shows the inventory exposed by the OpenEverest controller's `/metrics`
endpoint:

- clusters, providers and Instances;
- requested CPU, memory and storage;
- Instance health conditions;
- backup age.

Import the JSON from Grafana's dashboard import page and select the Prometheus
data source that scrapes the OpenEverest controller.

The dashboard requires Grafana 10 or newer and the Prometheus data source. It
does not require a Grafana plugin.

For multiple clusters, attach a stable `cluster` label during scraping or in the
remote-write path you query. Prometheus `external_labels` alone are not present
in that Prometheus server's local query results. The dashboard's **All** value
works when the label is absent on a single-cluster Prometheus.

The resource panels use `openeverest_instance_resource_requests`, which is
calculated from the Instance spec and configured replica counts. It is a lower
bound: provider defaults, sidecars, exporters and resources omitted from the
spec can be absent. The dashboard shows requested inventory, not actual CPU
consumption and not billable usage.

Keep the dashboard file with the OpenEverest version whose metric schema it
targets. Review the OpenEverest metrics reference when upgrading OpenEverest.
