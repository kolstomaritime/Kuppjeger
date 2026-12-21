# The Markedsloggen engine (headless, Linux). Built on the server by
# update.sh from the repository; the tests run as part of the build, so a
# version that fails its tests never replaces the running one.

FROM golang:1.24-bookworm AS build
WORKDIR /src
COPY go.mod ./
COPY . .
ARG VERSION=dev
RUN go vet . && go test -count=1 ./...
RUN CGO_ENABLED=0 go build -trimpath -tags timetzdata \
      -ldflags "-s -w -X main.engineVersion=${VERSION}" \
      -o /out/markedsloggen-engine .

# small, no shell: CA certificates and time zones only
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/markedsloggen-engine /usr/local/bin/markedsloggen-engine
ENV MARKEDSLOGGEN_DATA=/data \
    MARKEDSLOGGEN_LISTEN=:8080 \
    TZ=Europe/Oslo
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=6s --start-period=30s --retries=3 \
  CMD ["/usr/local/bin/markedsloggen-engine", "-healthcheck"]
ENTRYPOINT ["/usr/local/bin/markedsloggen-engine"]
