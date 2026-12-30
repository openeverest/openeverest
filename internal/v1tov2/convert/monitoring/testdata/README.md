# Fixtures of the monitoring conversion

- `monitoringclass-pmm.yaml`: the MonitoringClass of the monitoring-pmm chart (openeverest/monitoring-pmm `charts/monitoring-pmm`, release 0.1.2), as `helm template` renders it with the chart's default values, without its comments: class name `pmm`, controller name `openeverest.io/monitoring-pmm`, agent image `percona/pmm-client:3.8.0`, agent version 3.8.0, and the release name `monitoring-pmm`. Its parameters schemas are the chart's `generated/*-parameters-schema.yaml`, unchanged.

The tests read the MonitoringConfig and the DatabaseClusters of `internal/v1tov2/testdata`, which aren't monitored, and change copies of them and of this class to cover other configurations, so keep the file as it is.
