// Package grpcapi exposes the notification service over gRPC.
package grpcapi

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/types/known/timestamppb"

	notificationv1 "github.com/ViniciusMicarelli/digital-bank-platform/contracts/gen/go/bank/notification/v1"
	"github.com/ViniciusMicarelli/digital-bank-platform/packages/go-platform/grpcserver"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/notification-service/internal/application"
	"github.com/ViniciusMicarelli/digital-bank-platform/services/notification-service/internal/domain"
)

type Server struct {
	notificationv1.UnimplementedNotificationServiceServer
	app *application.Service
	// poll re-reads streams even without a NOTIFY (safety net).
	poll time.Duration
}

func NewServer(app *application.Service, poll time.Duration) *Server {
	return &Server{app: app, poll: poll}
}

func customer(id string) error {
	if id == "" {
		return grpcserver.Error(codes.InvalidArgument, "INVALID_ARGUMENT", "customer_id is required")
	}
	return nil
}

func optionalID(v string) (uuid.UUID, error) {
	if v == "" {
		return uuid.Nil, nil
	}
	id, err := uuid.Parse(v)
	if err != nil {
		return uuid.Nil, grpcserver.Error(codes.InvalidArgument, "INVALID_ARGUMENT", "ids must be UUIDs")
	}
	return id, nil
}

func pb(n domain.Notification) *notificationv1.Notification {
	out := &notificationv1.Notification{Id: n.ID.String(), AccountId: n.AccountID.String(), Category: string(n.Category),
		Title: n.Title, Body: n.Body, OccurredAt: timestamppb.New(n.OccurredAt), Read: n.ReadAt != nil}
	for _, c := range n.Channels {
		out.Channels = append(out.Channels, string(c))
	}
	return out
}

func internal(err error) error {
	return grpcserver.Error(codes.Unavailable, "RETRY_LATER", err.Error())
}

func (s *Server) ListNotifications(ctx context.Context, req *notificationv1.ListNotificationsRequest) (*notificationv1.ListNotificationsResponse, error) {
	if err := customer(req.GetCustomerId()); err != nil {
		return nil, err
	}
	before, err := optionalID(req.GetBeforeId())
	if err != nil {
		return nil, err
	}
	list, unread, err := s.app.List(ctx, req.GetCustomerId(), req.GetUnreadOnly(), before, int(req.GetLimit()))
	if err != nil {
		return nil, internal(err)
	}
	resp := &notificationv1.ListNotificationsResponse{UnreadCount: int32(unread)}
	for _, n := range list {
		resp.Notifications = append(resp.Notifications, pb(n))
	}
	return resp, nil
}

func (s *Server) MarkRead(ctx context.Context, req *notificationv1.MarkReadRequest) (*notificationv1.MarkReadResponse, error) {
	if err := customer(req.GetCustomerId()); err != nil {
		return nil, err
	}
	ids := make([]uuid.UUID, 0, len(req.GetIds()))
	for _, v := range req.GetIds() {
		id, err := optionalID(v)
		if err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	n, err := s.app.MarkRead(ctx, req.GetCustomerId(), ids)
	if err != nil {
		return nil, internal(err)
	}
	return &notificationv1.MarkReadResponse{Marked: int32(n)}, nil
}

func (s *Server) GetPreferences(ctx context.Context, req *notificationv1.GetPreferencesRequest) (*notificationv1.GetPreferencesResponse, error) {
	if err := customer(req.GetCustomerId()); err != nil {
		return nil, err
	}
	p, err := s.app.Preferences(ctx, req.GetCustomerId())
	if err != nil {
		return nil, internal(err)
	}
	return &notificationv1.GetPreferencesResponse{Preferences: &notificationv1.Preferences{Push: p.Push, Email: p.Email}}, nil
}

func (s *Server) UpdatePreferences(ctx context.Context, req *notificationv1.UpdatePreferencesRequest) (*notificationv1.UpdatePreferencesResponse, error) {
	if err := customer(req.GetCustomerId()); err != nil {
		return nil, err
	}
	p := domain.Preferences{Push: req.GetPreferences().GetPush(), Email: req.GetPreferences().GetEmail()}
	if err := s.app.SetPreferences(ctx, req.GetCustomerId(), p); err != nil {
		return nil, internal(err)
	}
	return &notificationv1.UpdatePreferencesResponse{Preferences: req.GetPreferences()}, nil
}

func (s *Server) Subscribe(req *notificationv1.SubscribeRequest, stream notificationv1.NotificationService_SubscribeServer) error {
	if err := customer(req.GetCustomerId()); err != nil {
		return err
	}
	after, err := optionalID(req.GetAfterId())
	if err != nil {
		return err
	}
	return s.app.Stream(stream.Context(), req.GetCustomerId(), after, s.poll, func(n domain.Notification) error {
		return stream.Send(&notificationv1.SubscribeResponse{Notification: pb(n)})
	})
}

// ---- push devices ----

func pushDevicePB(d domain.PushDevice) *notificationv1.PushDevice {
	return &notificationv1.PushDevice{Id: d.ID.String(), Platform: string(d.Platform),
		CreatedAt: timestamppb.New(d.CreatedAt), LastSeenAt: timestamppb.New(d.UpdatedAt)}
}

func pushError(err error) error {
	switch {
	case errors.Is(err, domain.ErrInvalidArgument):
		return grpcserver.Error(codes.InvalidArgument, "INVALID_ARGUMENT", err.Error())
	case errors.Is(err, domain.ErrNotFound):
		return grpcserver.Error(codes.NotFound, "NOT_FOUND", "device not found")
	case errors.Is(err, domain.ErrTooManyDevices):
		return grpcserver.Error(codes.FailedPrecondition, "TOO_MANY_DEVICES", "revoke a device before registering another")
	}
	return internal(err)
}

func (s *Server) RegisterPushDevice(ctx context.Context, req *notificationv1.RegisterPushDeviceRequest) (*notificationv1.RegisterPushDeviceResponse, error) {
	if err := customer(req.GetCustomerId()); err != nil {
		return nil, err
	}
	d, created, err := s.app.RegisterDevice(ctx, req.GetCustomerId(), req.GetPlatform(), req.GetToken(), req.GetSessionId())
	if err != nil {
		return nil, pushError(err)
	}
	return &notificationv1.RegisterPushDeviceResponse{Device: pushDevicePB(d), Created: created}, nil
}

func (s *Server) ListPushDevices(ctx context.Context, req *notificationv1.ListPushDevicesRequest) (*notificationv1.ListPushDevicesResponse, error) {
	if err := customer(req.GetCustomerId()); err != nil {
		return nil, err
	}
	list, err := s.app.ListDevices(ctx, req.GetCustomerId())
	if err != nil {
		return nil, pushError(err)
	}
	resp := &notificationv1.ListPushDevicesResponse{}
	for _, d := range list {
		resp.Devices = append(resp.Devices, pushDevicePB(d))
	}
	return resp, nil
}

func (s *Server) RevokePushDevice(ctx context.Context, req *notificationv1.RevokePushDeviceRequest) (*notificationv1.RevokePushDeviceResponse, error) {
	if err := customer(req.GetCustomerId()); err != nil {
		return nil, err
	}
	id, err := uuid.Parse(req.GetId())
	if err != nil {
		return nil, grpcserver.Error(codes.NotFound, "NOT_FOUND", "device not found") // not a UUID: not anybody's device
	}
	if err := s.app.RevokeDevice(ctx, req.GetCustomerId(), id); err != nil {
		return nil, pushError(err)
	}
	return &notificationv1.RevokePushDeviceResponse{}, nil
}

func pushPrefsPB(p domain.PushPreferences) *notificationv1.PushPreferences {
	return &notificationv1.PushPreferences{Transactions: p.Transactions, Security: p.Security, Billing: p.Billing}
}

func (s *Server) GetPushPreferences(ctx context.Context, req *notificationv1.GetPushPreferencesRequest) (*notificationv1.GetPushPreferencesResponse, error) {
	if err := customer(req.GetCustomerId()); err != nil {
		return nil, err
	}
	p, err := s.app.PushPreferences(ctx, req.GetCustomerId())
	if err != nil {
		return nil, pushError(err)
	}
	return &notificationv1.GetPushPreferencesResponse{Preferences: pushPrefsPB(p)}, nil
}

func (s *Server) UpdatePushPreferences(ctx context.Context, req *notificationv1.UpdatePushPreferencesRequest) (*notificationv1.UpdatePushPreferencesResponse, error) {
	if err := customer(req.GetCustomerId()); err != nil {
		return nil, err
	}
	p, err := s.app.UpdatePushPreferences(ctx, req.GetCustomerId(), req.Transactions, req.Security, req.Billing)
	if err != nil {
		return nil, pushError(err)
	}
	return &notificationv1.UpdatePushPreferencesResponse{Preferences: pushPrefsPB(p)}, nil
}
