{{/* AWS settings shared by the API and the egress proxy. On EKS leave credentialsSecret
empty and set the IRSA role ARNs; locally a Secret points them at the moto stand-in. */}}
{{- define "cubicle.awsEnv" -}}
{{- if .Values.aws.enabled }}
- {name: AWS_REGION, value: {{ .Values.aws.region | quote }}}
{{- with .Values.aws.endpoint }}
- {name: CUBICLE_AWS_ENDPOINT, value: {{ . | quote }}}
{{- end }}
{{- with .Values.aws.credentialsSecret }}
- name: AWS_ACCESS_KEY_ID
  valueFrom: {secretKeyRef: {name: {{ . }}, key: AWS_ACCESS_KEY_ID}}
- name: AWS_SECRET_ACCESS_KEY
  valueFrom: {secretKeyRef: {name: {{ . }}, key: AWS_SECRET_ACCESS_KEY}}
{{- end }}
{{- end }}
{{- end }}
