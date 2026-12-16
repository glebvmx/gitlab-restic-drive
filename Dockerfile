FROM python:3.13-slim-trixie AS base
RUN sed -i 's|http://deb.debian.org|https://deb.debian.org|g' /etc/apt/sources.list.d/debian.sources && \
    apt-get update -qq && apt-get install -y --no-install-recommends restic ca-certificates && \
    rm -rf /var/lib/apt/lists/*
ENV PYTHONUNBUFFERED=1 PYTHONDONTWRITEBYTECODE=1
WORKDIR /project

FROM base AS tests
ENV GOTOOLCHAIN=go1.27.5
RUN apt-get update -qq && apt-get install -y --no-install-recommends golang-go gcc libc6-dev prometheus age && \
    rm -rf /var/lib/apt/lists/*
WORKDIR /project/transport
COPY transport/go.* ./
RUN go mod download && go mod verify
COPY transport/ ./
WORKDIR /project
COPY app/ app/
COPY tests/ tests/
COPY monitoring/ monitoring/
ENV PYTHONPATH=/project/app
CMD ["sh","-ec","cd transport && go test -race ./... && go vet ./... && cd .. && python -m unittest discover -v -s tests && promtool check rules monitoring/rules.yml && promtool test rules monitoring/rules.test.yml"]

FROM base AS demo
COPY app/ app/
USER 65534:65534
ENTRYPOINT ["python", "app/demo.py"]
