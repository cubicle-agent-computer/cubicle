# Static binary on scratch: nothing to pull, nothing else in the image.
FROM scratch
COPY egress /egress
COPY ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
USER 65532:65532
ENTRYPOINT ["/egress"]
