package grpcdelivery

import (
	"fmt"
	"net"

	analyticsv1 "app/api/gen/go/analytics/v1"
	catalogv1 "app/api/gen/go/catalog/v1"
	orderv1 "app/api/gen/go/order/v1"
	"app/internal/analytics"
	grpcauth "app/internal/delivery/grpc/interceptor"
	"go.uber.org/zap"
	"google.golang.org/grpc"
	"google.golang.org/grpc/reflection"
)

// Server 包装 grpc.Server 与 listener。
type Server struct {
	grpcServer *grpc.Server
	listener   net.Listener
	log        *zap.Logger
	port       int
}

// Options gRPC 启动依赖。
type Options struct {
	Port          int
	Log           *zap.Logger
	Authenticator *grpcauth.Authenticator
	AnalyticsUC   *analytics.AnalyticsUsecase
	// Catalog / Order 为 nil 时不注册（拆分未启用时的默认形态）。
	Catalog *CatalogServer
	Order   *OrderServer
}

// NewServer 创建并注册服务（尚未 Listen）。
func NewServer(opts Options) (*Server, error) {
	if opts.Port <= 0 {
		return nil, fmt.Errorf("无效的 gRPC 端口: %d", opts.Port)
	}
	if opts.Authenticator == nil {
		return nil, fmt.Errorf("缺少 gRPC Authenticator")
	}
	log := opts.Log
	if log == nil {
		log = zap.NewNop()
	}

	gs := grpc.NewServer(
		grpc.UnaryInterceptor(opts.Authenticator.UnaryServerInterceptor()),
	)
	if opts.AnalyticsUC != nil {
		analyticsv1.RegisterAnalyticsServiceServer(gs, NewAnalyticsServer(opts.AnalyticsUC))
	}
	if opts.Catalog != nil {
		catalogv1.RegisterCatalogServiceServer(gs, opts.Catalog)
	}
	if opts.Order != nil {
		orderv1.RegisterOrderServiceServer(gs, opts.Order)
	}
	reflection.Register(gs)

	lis, err := net.Listen("tcp", fmt.Sprintf(":%d", opts.Port))
	if err != nil {
		return nil, fmt.Errorf("监听 gRPC 端口失败: %w", err)
	}
	return &Server{grpcServer: gs, listener: lis, log: log, port: opts.Port}, nil
}

// Serve 阻塞服务（应在 goroutine 中调用）。
func (s *Server) Serve() error {
	s.log.Info("gRPC 服务启动", zap.Int("port", s.port))
	return s.grpcServer.Serve(s.listener)
}

// GracefulStop 优雅停止。
func (s *Server) GracefulStop() {
	if s == nil || s.grpcServer == nil {
		return
	}
	s.grpcServer.GracefulStop()
}
