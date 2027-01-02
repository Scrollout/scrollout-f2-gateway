{{/* Labels of each object. */}}
{{- define "f2.labels" -}}
app.kubernetes.io/part-of: scrollout-f2
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end }}

{{/* Selects the pods of one part: include "f2.pods" "mta-in" */}}
{{- define "f2.pods" -}}
matchLabels: { app: {{ . | quote }} }
{{- end }}

{{/* Selects the pods of one proxy: include "f2.proxyPods" "admin" */}}
{{- define "f2.proxyPods" -}}
namespaceSelector:
  matchLabels: { kubernetes.io/metadata.name: envoy-gateway-system }
podSelector:
  matchLabels: { gateway.envoyproxy.io/owning-gateway-name: {{ . | quote }} }
{{- end }}

{{/* The cluster DNS, as the target of a NetworkPolicy. */}}
{{- define "f2.toClusterDns" -}}
to:
  - namespaceSelector: { matchLabels: { kubernetes.io/metadata.name: kube-system } }
    podSelector: { matchLabels: { k8s-app: kube-dns } }
ports: [{ protocol: UDP, port: 53 }, { protocol: TCP, port: 53 }]
{{- end }}

{{/* A TCP port list for a NetworkPolicy. */}}
{{- define "f2.tcpPorts" -}}
{{- range . }}
- { protocol: TCP, port: {{ . }} }
{{- end }}
{{- end }}

{{/*
The volume with the certificate for the login at PostgreSQL.
The name in it is the service account, and the name of the database role.
include "f2.databaseCertificate" (dict "role" "config-read" "group" 65532)
*/}}
{{- define "f2.databaseCertificate" -}}
name: database-certificate
csi:
  driver: csi.cert-manager.io
  readOnly: true
  volumeAttributes:
    csi.cert-manager.io/issuer-name: database-ca
    csi.cert-manager.io/issuer-kind: Issuer
    csi.cert-manager.io/common-name: {{ .role | quote }}
    csi.cert-manager.io/duration: 24h
    csi.cert-manager.io/key-usages: digital signature,client auth
    csi.cert-manager.io/key-algorithm: ECDSA
    csi.cert-manager.io/key-size: "384"
    csi.cert-manager.io/key-encoding: PKCS8
    csi.cert-manager.io/fs-group: {{ .group | quote }}
{{- end }}

{{/*
The volume with the certificate of a port with HTTPS behind the admin proxy.
include "f2.serverCertificate" (dict "context" . "part" "admin-ui" "group" 65532)
*/}}
{{- define "f2.serverCertificate" -}}
name: server-certificate
csi:
  driver: csi.cert-manager.io
  readOnly: true
  volumeAttributes:
    csi.cert-manager.io/issuer-name: service-ca
    csi.cert-manager.io/issuer-kind: Issuer
    csi.cert-manager.io/dns-names: {{ include "f2.serviceName" . }}
    csi.cert-manager.io/duration: 24h
    csi.cert-manager.io/key-usages: digital signature,server auth
    csi.cert-manager.io/key-algorithm: ECDSA
    csi.cert-manager.io/key-size: "384"
    csi.cert-manager.io/key-encoding: PKCS8
    csi.cert-manager.io/fs-group: {{ .group | quote }}
{{- end }}

{{/* The name in this certificate: include "f2.serviceName" (dict "context" . "part" "admin-ui") */}}
{{- define "f2.serviceName" -}}
{{ .part }}.{{ .context.Release.Namespace }}.svc
{{- end }}

{{/* The admin proxy speaks HTTPS with this part, and checks the name in its certificate: include "f2.proxyTls" (dict "context" . "part" "admin-ui") */}}
{{- define "f2.proxyTls" -}}
apiVersion: gateway.networking.k8s.io/v1
kind: BackendTLSPolicy
metadata:
  name: {{ .part }}
  labels: {{- include "f2.labels" .context | nindent 4 }}
spec:
  targetRefs: [{ group: "", kind: Service, name: {{ .part }} }]
  validation:
    hostname: {{ include "f2.serviceName" . }}
    # Envoy Gateway reads only the certificate of the CA from this Secret.
    caCertificateRefs: [{ group: "", kind: Secret, name: service-ca }]
{{- end }}

{{/* The key that each certificate of F2 has: ECDSA with P-384. A CertificateRequestPolicy with this rule refuses each other key. */}}
{{- define "f2.certificateKeyRule" -}}
privateKey: { algorithm: ECDSA, minSize: 384, maxSize: 384 }
{{- end }}

{{/* Security settings that each container of F2 has. */}}
{{- define "f2.containerSecurity" -}}
allowPrivilegeEscalation: false
readOnlyRootFilesystem: true
capabilities: { drop: [ALL] }
{{- end }}

{{/*
A route for one admin host. Only this template makes such routes, so each one sets HSTS.
include "f2.adminRoute" (dict "context" . "name" "login" "host" "login.example" "rules" $rules)
Each rule: service, port, and as an option methods.
Or: path, a regular expression, and answer, the HTTPRouteFilter that answers itself.
*/}}
{{- define "f2.adminRoute" -}}
apiVersion: gateway.networking.k8s.io/v1
kind: HTTPRoute
metadata:
  name: {{ .name }}
  labels: {{- include "f2.labels" .context | nindent 4 }}
spec:
  parentRefs: [{ name: admin, sectionName: https }]
  hostnames: [{{ .host | quote }}]
  rules:
    {{- range $rule := .rules }}
    - filters:
        - type: ResponseHeaderModifier
          responseHeaderModifier:
            set: [{ name: Strict-Transport-Security, value: max-age=31536000; includeSubDomains }]
        {{- with .answer }}
        - type: ExtensionRef
          extensionRef: { group: gateway.envoyproxy.io, kind: HTTPRouteFilter, name: {{ . }} }
        {{- end }}
      {{- with .service }}
      backendRefs: [{ name: {{ . }}, port: {{ $rule.port }} }]
      {{- end }}
      {{- with .path }}
      matches: [{ path: { type: RegularExpression, value: {{ . | quote }} } }]
      {{- end }}
      {{- with .methods }}
      matches:
        {{- range . }}
        - method: {{ . }}
        {{- end }}
      {{- end }}
    {{- end }}
{{- end }}

{{/* A percent sign without two hexadecimal digits after it, in the path. The HTTP server of Go would answer it with plain text. */}}
{{- define "f2.wrongPath" -}}
[^?]*%([^0-9A-Fa-f?].*|[0-9A-Fa-f][^0-9A-Fa-f].*|[0-9A-Fa-f]?)
{{- end }}

{{/*
The errors that the proxy makes itself for one route, e.g. while a part is away. By default, their text names the fault of the connection.
A program gets the format of the settings API (RFC 9457), and a person gets a page.
include "f2.proxyErrors" (dict "context" . "name" "settings-api" "format" "problem")
*/}}
{{- define "f2.proxyErrors" -}}
apiVersion: gateway.envoyproxy.io/v1alpha1
kind: BackendTrafficPolicy
metadata:
  name: {{ .name }}
  labels: {{- include "f2.labels" .context | nindent 4 }}
spec:
  targetRefs: [{ group: gateway.networking.k8s.io, kind: HTTPRoute, name: {{ .name }} }]
  responseOverride:
    # Local: the errors of the part itself stay as they are.
    {{- $errors := list
      (dict "start" 400 "status" 400 "type" "malformed" "title" "The request is not correct")
      (dict "start" 500 "status" 503 "type" "unavailable" "title" "Try again later") }}
    {{- $texts := .context.Files.Get "files/error-pages/en.json" | fromJson }}
    {{- range $errors }}
    - source: Local
      match: { statusCodes: [{ type: Range, range: { start: {{ .start }}, end: {{ add .start 99 }} } }] }
      response:
        statusCode: {{ .status }}
        contentType: {{ if eq $.format "page" }}text/html; charset=utf-8{{ else }}application/problem+json{{ end }}
        # This answer does not get the headers of the route.
        header:
          set:
            {{- include "f2.errorHeaders" $.format | nindent 12 }}
        body:
          type: Inline
          inline: {{ if eq $.format "page" }}{{ include "f2.errorPage" (dict "texts" $texts "type" .type) | quote }}{{ else }}{{ include "f2.problem" . | quote }}{{ end }}
    {{- end }}
{{- end }}

{{/* Headers of an error that the proxy makes itself: include "f2.errorHeaders" "problem" */}}
{{- define "f2.errorHeaders" -}}
- { name: Strict-Transport-Security, value: max-age=31536000; includeSubDomains }
- { name: Cache-Control, value: no-store }
- { name: X-Content-Type-Options, value: nosniff }
{{- if eq . "page" }}
- { name: Referrer-Policy, value: no-referrer }
- { name: Content-Security-Policy, value: "default-src 'none'; form-action 'none'; frame-ancestors 'none'; base-uri 'none'" }
{{- end }}
{{- end }}

{{/* `type` is the address in contracts/common.tsp. `instance` finds the entry in the log of the proxy. */}}
{{- define "f2.problem" -}}
{"type":"https://github.com/Scrollout/scrollout-f2-gateway/blob/main/docs/problems.md#{{ .type }}","title":"{{ .title }}","status":{{ .status }},"instance":"urn:uuid:%{{ .id | default "REQ(X-REQUEST-ID)" }}%"}
{{- end }}

{{/*
The browser gives the colours, because the style sheet can be away too. All words come from files/error-pages/en.json.
include "f2.errorPage" (dict "texts" $texts "type" "unavailable")
*/}}
{{- define "f2.errorPage" -}}
<!DOCTYPE html><html lang="{{ include "f2.pageText" (list .texts "language") }}"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><meta name="color-scheme" content="light dark"><title>{{ include "f2.pageText" (list .texts (print .type ".title")) }} ({{ include "f2.pageText" (list .texts "product") }})</title></head><body><main><h1>{{ include "f2.pageText" (list .texts (print .type ".title")) }}</h1><p>{{ include "f2.pageText" (list .texts (print .type ".text")) }}</p></main></body></html>
{{- end }}

{{/* One text of a page. An absent one stops the installation. */}}
{{- define "f2.pageText" -}}
{{ required (print "files/error-pages/en.json does not have the text " (index . 1)) (index (index . 0) (index . 1)) | html }}
{{- end }}

{{/* Gives one service account the right to use one policy. */}}
{{- define "f2.certificatePolicyUse" -}}
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: {{ .policy }}-use
  labels: {{- include "f2.labels" .context | nindent 4 }}
rules:
  - apiGroups: [policy.cert-manager.io]
    resources: [certificaterequestpolicies]
    verbs: [use]
    resourceNames: [{{ .policy }}]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: {{ .policy }}-use
  labels: {{- include "f2.labels" .context | nindent 4 }}
roleRef: { apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: {{ .policy }}-use }
subjects: [{ kind: ServiceAccount, name: {{ .account }}, namespace: {{ .namespace }} }]
{{- end }}

{{/* The login at PostgreSQL with the certificate: include "f2.databaseEnvironment" (dict "context" . "role" "config-read" "database" "settings") */}}
{{- define "f2.databaseEnvironment" -}}
- { name: PGHOST, value: postgresql.{{ .context.Release.Namespace }}.svc }
- { name: PGDATABASE, value: {{ .database }} }
- { name: PGUSER, value: {{ .role }} }
- { name: PGSSLMODE, value: verify-full }
- { name: PGSSLNEGOTIATION, value: direct }
- { name: PGSSLROOTCERT, value: /certificates/ca.crt }
- { name: PGSSLCERT, value: /certificates/tls.crt }
- { name: PGSSLKEY, value: /certificates/tls.key }
{{- end }}

{{/* Security settings of a pod with an own service. */}}
{{- define "f2.podSecurity" -}}
runAsNonRoot: true
runAsUser: 65532
runAsGroup: 65532
fsGroup: 65532
seccompProfile: { type: RuntimeDefault }
{{- end }}

{{/*
The probes of an own service. A network rule knows the address of a new pod only a moment after its start,
so a pod behind a proxy waits before it is ready. Without the wait, its first requests get an error.
*/}}
{{- define "f2.probes" -}}
readinessProbe: { httpGet: { path: /readyz, port: 8082 }, initialDelaySeconds: 3, periodSeconds: 2 }
livenessProbe: { httpGet: { path: /healthz, port: 8082 }, periodSeconds: 10, timeoutSeconds: 2 }
{{- end }}

{{/* The address of the identity provider. Without an own one, a site uses the optional Keycloak. */}}
{{- define "f2.issuer" -}}
{{- if .Values.keycloak.enabled -}}
https://{{ required "Set hosts.login" .Values.hosts.login }}/realms/f2
{{- else -}}
{{ required "Set identityProvider.issuer, or keycloak.enabled" .Values.identityProvider.issuer }}
{{- end }}
{{- end }}

{{/* The own host names on the admin network, as JSON. A site with its own identity provider has no login host. */}}
{{- define "f2.adminHostNames" -}}
{{ concat (list .Values.hosts.admin .Values.hosts.api) (compact (list .Values.hosts.login)) | toJson }}
{{- end }}

{{/* A pod reaches the admin hosts under their public names, through the admin proxy. */}}
{{- define "f2.adminHosts" -}}
- ip: {{ .Values.addresses.admin | quote }}
  hostnames: {{ prepend (compact (list .Values.hosts.login)) .Values.hosts.api | toJson }}
{{- end }}

{{/*
The certificate of the test CA, without its key, and the one of the CA of the company, if the values have it.
Programs in Go add each file of SSL_CERT_DIR to the public CAs.
*/}}
{{- define "f2.trustedCertificates" -}}
name: trusted-certificates
{{- if .Values.identityProvider.certificateAuthority }}
projected:
  sources:
    - secret: { name: test-ca, items: [{ key: tls.crt, path: test-ca.crt }] }
    - configMap: { name: identity-provider-ca }
{{- else }}
secret:
  secretName: test-ca
  items: [{ key: tls.crt, path: test-ca.crt }]
{{- end }}
{{- end }}

{{/* Annotations of a pod with these certificates. The programs read them only at their start, so a new one replaces the pod. */}}
{{- define "f2.trustAnnotations" -}}
{{- with .Values.identityProvider.certificateAuthority -}}
annotations: { checksum/identity-provider-ca: {{ sha256sum . }} }
{{- end }}
{{- end }}

{{/* The mail servers as JSON. Each template gets them from here, so none accepts another form. */}}
{{- define "f2.mailServers" -}}
{{- $form := "Set mailServers to a list with name and address" }}
{{- $servers := .Values.mailServers }}
{{- if or (not (kindIs "slice" $servers)) (empty $servers) }}{{ fail $form }}{{ end }}
{{- range $servers }}
{{- if not (kindIs "map" .) }}{{ fail $form }}{{ end }}
{{- if or (empty .name) (empty .address) }}{{ fail $form }}{{ end }}
{{- end }}
{{- $servers | toJson }}
{{- end }}

{{/* One value of each mail server as JSON, in order: include "f2.eachMailServer" (dict "context" . "value" "name") */}}
{{- define "f2.eachMailServer" -}}
{{- $values := list }}
{{- range include "f2.mailServers" .context | fromJsonArray }}{{ $values = append $values (index . $.value) }}{{ end }}
{{- $values | toJson }}
{{- end }}

{{/*
One `local` volume on each server. The folder must exist there.
include "f2.localVolumes" (dict "context" . "servers" (list "server-1") "name" "settings-copy" "claim" "settings-copy-smtp-access" "size" "1Gi")
*/}}
{{- define "f2.localVolumes" -}}
{{- range $i, $server := .servers }}
---
apiVersion: v1
kind: PersistentVolume
metadata:
  name: f2-{{ $.name }}-{{ $i }}
  labels: {{- include "f2.labels" $.context | nindent 4 }}
  annotations: { helm.sh/resource-policy: keep }
spec:
  capacity: { storage: {{ $.size }} }
  accessModes: [ReadWriteOnce]
  persistentVolumeReclaimPolicy: Retain
  storageClassName: f2-local
  claimRef: { namespace: {{ $.context.Release.Namespace }}, name: {{ $.claim }}-{{ $i }} }
  local: { path: /var/lib/f2/{{ $.name }} }
  nodeAffinity:
    required:
      nodeSelectorTerms:
        - matchExpressions: [{ key: kubernetes.io/hostname, operator: In, values: [{{ $server | quote }}] }]
{{- end }}
{{- end }}

{{/* A mail pod stays on its server, also while the server is away. With the taint of F2, a server runs only the mail pods. */}}
{{- define "f2.mailTolerations" -}}
- { key: scrollout-f2/mail-server-only, operator: Exists, effect: NoSchedule }
- { key: node.kubernetes.io/not-ready, operator: Exists, effect: NoExecute }
- { key: node.kubernetes.io/unreachable, operator: Exists, effect: NoExecute }
{{- end }}
