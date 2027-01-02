{{- if .Values.alertmanager.enabled }}
{{- if not .Values.alertmanager.ntfySecret }}
{{- fail "alertmanager.ntfySecret is required when alerting is enabled" }}
{{- end }}
apiVersion: v1
kind: ConfigMap
metadata:
  name: {{ .Release.Name }}-alertmanager
  labels:
    {{- include "obs.labels" . | nindent 4 }}
data:
  alertmanager.yml: |
    {{- .Files.Get "files/alertmanager.yml" | nindent 4 }}
  alertmanager_ntfy.py: |
    {{- .Files.Get "files/alertmanager_ntfy.py" | nindent 4 }}
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: {{ .Release.Name }}-alertmanager
  labels:
    {{- include "obs.labels" . | nindent 4 }}
spec:
  replicas: 1
  strategy: {type: Recreate}
  selector:
    matchLabels:
      app.kubernetes.io/instance: {{ .Release.Name }}
      app.kubernetes.io/component: alertmanager
  template:
    metadata:
      labels:
        {{- include "obs.labels" . | nindent 8 }}
        app.kubernetes.io/component: alertmanager
      annotations:
        checksum/config: {{ printf "%s%s" (.Files.Get "files/alertmanager.yml") (.Files.Get "files/alertmanager_ntfy.py") | sha256sum }}
    spec:
      automountServiceAccountToken: false
      securityContext:
        runAsNonRoot: true
        runAsUser: 65534
        runAsGroup: 65534
        fsGroup: 65534
        fsGroupChangePolicy: OnRootMismatch
        seccompProfile: {type: RuntimeDefault}
      containers:
        - name: alertmanager
          image: {{ .Values.images.alertmanager }}
          args:
            - --config.file=/etc/alertmanager/alertmanager.yml
            - --storage.path=/alertmanager
            - --web.listen-address=0.0.0.0:9093
          ports: [{name: http, containerPort: 9093}]
          readinessProbe: {httpGet: {path: /-/ready, port: http}}
          startupProbe: {httpGet: {path: /-/ready, port: http}, periodSeconds: 5, failureThreshold: 60}
          securityContext:
            {{- include "obs.security" . | nindent 12 }}
          resources:
            {{- toYaml .Values.alertmanager.resources | nindent 12 }}
          volumeMounts:
            - {name: config, mountPath: /etc/alertmanager, readOnly: true}
            - {name: data, mountPath: /alertmanager}
            - {name: tmp, mountPath: /tmp}
        - name: ntfy-relay
          image: {{ .Values.images.ntfy }}
          command: [python, /app/alertmanager_ntfy.py]
          env:
            - {name: PYTHONDONTWRITEBYTECODE, value: "1"}
            - {name: CLUSTER_NAME, value: {{ .Values.cluster | quote }}}
            - {name: NTFY_URL_FILE, value: /run/secrets/ntfy-webhook-url}
          ports: [{name: ntfy-http, containerPort: 8080}]
          readinessProbe: {tcpSocket: {port: ntfy-http}}
          securityContext:
            {{- include "obs.security" . | nindent 12 }}
          resources:
            {{- toYaml .Values.alertmanager.resources | nindent 12 }}
          volumeMounts:
            - {name: config, mountPath: /app/alertmanager_ntfy.py, subPath: alertmanager_ntfy.py, readOnly: true}
            - {name: ntfy-secret, mountPath: /run/secrets, readOnly: true}
            - {name: tmp, mountPath: /tmp}
      volumes:
        - name: config
          configMap: {name: {{ .Release.Name }}-alertmanager}
        - name: data
          emptyDir: {sizeLimit: 128Mi}
        - name: tmp
          emptyDir: {sizeLimit: 16Mi}
        - name: ntfy-secret
          secret:
            secretName: {{ .Values.alertmanager.ntfySecret }}
            defaultMode: 0440
---
apiVersion: v1
kind: Service
metadata:
  name: {{ .Release.Name }}-alertmanager
  labels:
    {{- include "obs.labels" . | nindent 4 }}
spec:
  type: ClusterIP
  selector:
    app.kubernetes.io/instance: {{ .Release.Name }}
    app.kubernetes.io/component: alertmanager
  ports:
    - {name: http, port: 9093, targetPort: 9093}
---
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata:
  name: {{ .Release.Name }}-alertmanager-ingress
spec:
  podSelector:
    matchLabels:
      app.kubernetes.io/instance: {{ .Release.Name }}
      app.kubernetes.io/component: alertmanager
  policyTypes: [Ingress]
  ingress:
    - from:
        - podSelector:
            matchLabels:
              app.kubernetes.io/instance: {{ .Release.Name }}
              app.kubernetes.io/component: prometheus
      ports:
        - {protocol: TCP, port: 9093}
---
apiVersion: cilium.io/v2
kind: CiliumNetworkPolicy
metadata:
  name: {{ .Release.Name }}-alertmanager-ntfy
spec:
  endpointSelector:
    matchLabels:
      app.kubernetes.io/instance: {{ .Release.Name }}
      app.kubernetes.io/component: alertmanager
  egress:
    - toEndpoints:
        - matchLabels:
            k8s:io.kubernetes.pod.namespace: kube-system
            k8s:k8s-app: kube-dns
      toPorts:
        - ports:
            - {port: "53", protocol: ANY}
          rules:
            dns:
              - matchName: {{ .Values.alertmanager.ntfyHost | quote }}
    - toFQDNs:
        - matchName: {{ .Values.alertmanager.ntfyHost | quote }}
      toPorts:
        - ports:
            - {port: "443", protocol: TCP}
{{- end }}
