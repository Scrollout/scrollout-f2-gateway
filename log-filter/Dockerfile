# One target for each platform program in deploy/platform/images.txt: the original image and the log filter.
# After an update of a platform chart, "make check" compares the versions here with those of the chart.
FROM golang:1.27.5-trixie@sha256:9e90ede802d84ae4c908cea5ebd9751386bd5c925d94e51c45b38844341e4e50 AS build
WORKDIR /src
COPY . .
RUN --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -trimpath -buildvcs=false -ldflags="-s -w" -o /out/log-filter ./cmd/log-filter

FROM quay.io/jetstack/cert-manager-controller:v1.22.0@sha256:cf1702d844d598bb53e8a4dd4effe4f841b3794859283f82fb8f450dd0e46802 AS cert-manager-controller
COPY --from=build /out/log-filter /log-filter
ENV LOG_FILTER_PROGRAM=/app/cmd/controller/controller
ENTRYPOINT ["/log-filter"]

FROM quay.io/jetstack/cert-manager-webhook:v1.22.0@sha256:22153db422d5069ee492b77d62891e4b8b9ab9dd11f18eaee0ff24d4af89ee5b AS cert-manager-webhook
COPY --from=build /out/log-filter /log-filter
ENV LOG_FILTER_PROGRAM=/app/cmd/webhook/webhook
ENTRYPOINT ["/log-filter"]

FROM quay.io/jetstack/cert-manager-cainjector:v1.22.0@sha256:bdadc8b553f396f148ad62586b573f8faf47a1e4fc4891114374e1ac387aa7ca AS cert-manager-cainjector
COPY --from=build /out/log-filter /log-filter
ENV LOG_FILTER_PROGRAM=/app/cmd/cainjector/cainjector
ENTRYPOINT ["/log-filter"]

FROM quay.io/jetstack/cert-manager-startupapicheck:v1.22.0@sha256:311055fc234654f6a1fa2d2ab3056e4e50c78bd5bad8874122da53ff19cb151b AS cert-manager-startupapicheck
COPY --from=build /out/log-filter /log-filter
ENV LOG_FILTER_PROGRAM=/startupapicheck
ENTRYPOINT ["/log-filter"]

FROM quay.io/jetstack/cert-manager-csi-driver:v0.16.1@sha256:00493ba0324911cd93db80e9012076931053100b4d53bedd5fb574fc4c6aca8b AS cert-manager-csi-driver
COPY --from=build /out/log-filter /log-filter
ENV LOG_FILTER_PROGRAM=/ko-app/cmd
ENTRYPOINT ["/log-filter"]

FROM quay.io/jetstack/csi-node-driver-registrar:v2.18.0@sha256:b7fefd08651f00ac4df1a196ed4c621c2451fbb899297fe9fad9e36c667af0c0 AS csi-node-driver-registrar
COPY --from=build /out/log-filter /log-filter
ENV LOG_FILTER_PROGRAM=/csi-node-driver-registrar
ENTRYPOINT ["/log-filter"]

FROM quay.io/jetstack/livenessprobe:v2.20.0@sha256:19f2cf2f40e1987c7943945deca5f65cd4e4bf5cc0657fc78a5df131861578e8 AS livenessprobe
COPY --from=build /out/log-filter /log-filter
ENV LOG_FILTER_PROGRAM=/livenessprobe
ENTRYPOINT ["/log-filter"]

FROM docker.io/envoyproxy/gateway:v1.10.1@sha256:2a44052a88f02ae07e693543b19f88a8b800e6487433b9ec63d3eefff05cf9fd AS envoy-gateway
# The pods start this program by its name, so the filter has the same name and comes first in PATH.
COPY --from=build /out/log-filter /log-filter/envoy-gateway
ENV PATH=/log-filter:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
ENV LOG_FILTER_PROGRAM=/usr/local/bin/envoy-gateway
ENTRYPOINT ["/log-filter/envoy-gateway"]

FROM registry.k8s.io/dns/k8s-dns-node-cache:1.26.8@sha256:bc6e64e2c85956af2fcc0aa720086410d41b4f31f378c9a92646fecc85cd4739 AS k8s-dns-node-cache
COPY --from=build /out/log-filter /log-filter
ENV LOG_FILTER_PROGRAM=/node-cache
ENTRYPOINT ["/log-filter"]
