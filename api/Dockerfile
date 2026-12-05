# Static control API plus a static kubectl, on scratch. Nothing to pull.
FROM scratch
COPY cubicle-api /cubicle-api
COPY kubectl /usr/local/bin/kubectl
ENV PATH=/usr/local/bin
USER 65532:65532
ENTRYPOINT ["/cubicle-api"]
