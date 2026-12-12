// Package tracing 认证链路的 OpenTelemetry span 薄封装。
//
// 默认全局 provider 是 no-op；接入 OTel SDK（OTLP/Jaeger 等）后自动生效，
// 业务代码无需感知具体 exporter。
package tracing

import (
	"context"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

const instrumentationName = "wys/auth"

// Start 开启认证 span。
func Start(ctx context.Context, name string, attrs ...attribute.KeyValue) (context.Context, trace.Span) {
	return otel.Tracer(instrumentationName).Start(ctx, name, trace.WithAttributes(attrs...))
}

// String 构造字符串属性，避免业务层直接依赖 otel/attribute。
func String(key, value string) attribute.KeyValue {
	return attribute.String(key, value)
}

// End 结束 span；err 非空时标记为错误。
func End(span trace.Span, err error) {
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
	}
	span.End()
}
