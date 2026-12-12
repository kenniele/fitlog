# syntax=docker/dockerfile:1.7

FROM golang:1.25-alpine AS build
WORKDIR /src

RUN apk add --no-cache git ca-certificates tzdata

COPY go.mod go.sum* ./
RUN go mod download

COPY . .

RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" \
    -o /out/fitlog ./cmd/fitlog

# MediaPipe publishes Linux x86_64 wheels. Build for the production CPU architecture.
FROM python:3.11-slim-bookworm
RUN apt-get update && apt-get install -y --no-install-recommends \
    ca-certificates ffmpeg libgl1 libgles2 libegl1 libseccomp2 libglib2.0-0 libportaudio2 tzdata wget \
    && rm -rf /var/lib/apt/lists/*
WORKDIR /app
COPY motionlab/worker/requirements.txt /tmp/motion-requirements.txt
RUN pip install --no-cache-dir --only-binary=:all: -r /tmp/motion-requirements.txt
RUN mkdir -p /opt/fitlog/models && \
    wget -q https://storage.googleapis.com/mediapipe-models/pose_landmarker/pose_landmarker_full/float16/1/pose_landmarker_full.task \
      -O /opt/fitlog/models/pose_landmarker_full.task && \
    echo "5134a3aad27a58b93da0088d431f366da362b44e3ccfbe3462b3827a839011b1  /opt/fitlog/models/pose_landmarker_full.task" | sha256sum -c -
RUN useradd --uid 10001 --create-home fitlog && \
    install -d -m 700 -o fitlog -g fitlog /var/lib/fitlog/chatgpt /var/lib/fitlog/motion
COPY motionlab/worker/ ./motionlab/worker/
COPY --from=build /out/fitlog /usr/local/bin/fitlog
ENV MOTION_LAB_ROOT=/var/lib/fitlog/motion MPLCONFIGDIR=/tmp/matplotlib XDG_CACHE_HOME=/tmp/fitlog-cache
USER fitlog
RUN python -c "from motionlab.worker.tracking import PoseEstimator; PoseEstimator().close()"
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/fitlog"]
CMD ["server"]
