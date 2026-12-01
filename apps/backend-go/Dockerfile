FROM --platform=$BUILDPLATFORM golang:1.27.4-bookworm AS build

ARG TARGETARCH

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN mkdir -p /out \
	&& CGO_ENABLED=0 GOOS=linux GOARCH=${TARGETARCH} go build -trimpath -tags lambda.norpc -ldflags="-s -w" -o /out/bootstrap .

FROM public.ecr.aws/lambda/provided:al2023

COPY --from=build /out/bootstrap ${LAMBDA_TASK_ROOT}/bootstrap

CMD ["bootstrap"]
