package device

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"
)

func fixedNow() time.Time {
	return time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
}

func newTestService(repo Repository) *Service {
	return NewService(repo).WithClock(fixedNow)
}

func telemetryItem(msgID, metric string, value float64, at time.Time) TelemetryInput {
	return TelemetryInput{Metric: metric, Value: value, RecordedAt: at, ClientMsgID: msgID}
}

func mustBind(t *testing.T, svc *Service, userID, sn string) {
	t.Helper()
	if _, err := svc.BindDevice(context.Background(), userID, BindDeviceInput{
		SN: sn, Name: "手环", FirmwareVersion: "1.2.3",
	}); err != nil {
		t.Fatalf("绑定失败: %v", err)
	}
}

func TestBindDevice_NormalizesSN(t *testing.T) {
	repo := newMemRepo()
	svc := newTestService(repo)

	bound, err := svc.BindDevice(context.Background(), "u1", BindDeviceInput{
		SN: "  acme-001 ", Name: " 手环 ", FirmwareVersion: " v1.2.3-rc1 ",
	})
	if err != nil {
		t.Fatal(err)
	}
	// 去空白 + 大写：客户端用 sn001 / SN001 查询都能命中同一行。
	if bound.SN != "ACME-001" {
		t.Fatalf("sn = %q", bound.SN)
	}
	if bound.Name != "手环" || bound.FirmwareVersion != "v1.2.3-rc1" {
		t.Fatalf("got %+v", bound)
	}
	if bound.LastSeenAt != nil {
		t.Fatalf("刚绑定不应有 last_seen_at: %v", *bound.LastSeenAt)
	}

	// 重复绑定只更新，不新增。
	if _, err := svc.BindDevice(context.Background(), "u1", BindDeviceInput{SN: "ACME-001"}); err != nil {
		t.Fatal(err)
	}
	list, err := svc.ListDevices(context.Background(), "u1")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		t.Fatalf("重复绑定产生了 %d 条", len(list))
	}
	// 只补传 SN 时不能把已登记的固件版本清空。
	if list[0].FirmwareVersion != "v1.2.3-rc1" || list[0].Name != "手环" {
		t.Fatalf("空字段覆盖了旧值: %+v", list[0])
	}
}

func TestBindDevice_InvalidSN(t *testing.T) {
	svc := newTestService(newMemRepo())
	cases := []struct{ name, sn string }{
		{"空", ""},
		{"纯空白", "   "},
		{"含空格", "acme 001"},
		{"含中文", "手环001"},
		{"含斜杠", "acme/001"},
		{"超长", strings.Repeat("A", MaxDeviceSNLen+1)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := svc.BindDevice(context.Background(), "u1", BindDeviceInput{SN: tc.sn}); !errors.Is(err, ErrSNInvalid) {
				t.Fatalf("want ErrSNInvalid, got %v", err)
			}
		})
	}
}

func TestBindDevice_InvalidFirmware(t *testing.T) {
	svc := newTestService(newMemRepo())
	if _, err := svc.BindDevice(context.Background(), "u1", BindDeviceInput{
		SN: "ACME-001", FirmwareVersion: "1.2.3 (beta)",
	}); !errors.Is(err, ErrDeviceFieldInvalid) {
		t.Fatalf("want ErrDeviceFieldInvalid, got %v", err)
	}
}

// 核心幂等用例：同一 client_msg_id 重传不重复落点，accepted/duplicated 要对得上。
func TestReportTelemetry_Idempotent(t *testing.T) {
	repo := newMemRepo()
	svc := newTestService(repo)
	mustBind(t, svc, "u1", "ACME-001")

	now := fixedNow()
	items := []TelemetryInput{
		telemetryItem("m-1", "heart_rate", 72, now.Add(-2*time.Minute)),
		telemetryItem("m-2", "battery.level", 0.87, now.Add(-1*time.Minute)),
	}

	first, err := svc.ReportTelemetry(context.Background(), "u1", "acme-001", items)
	if err != nil {
		t.Fatal(err)
	}
	if first.Accepted != 2 || first.Duplicated != 0 {
		t.Fatalf("首次上报 = %+v", first)
	}

	// 断网重连后整批重传：一条都不能重复。
	second, err := svc.ReportTelemetry(context.Background(), "u1", "ACME-001", items)
	if err != nil {
		t.Fatal(err)
	}
	if second.Accepted != 0 || second.Duplicated != 2 {
		t.Fatalf("重传 = %+v", second)
	}
	if got := repo.telemetryCount(); got != 2 {
		t.Fatalf("库里实际点数 = %d，期望 2", got)
	}

	// 半新半旧：新增 1 条、命中 1 条。
	mixed := []TelemetryInput{items[0], telemetryItem("m-3", "heart_rate", 75, now)}
	third, err := svc.ReportTelemetry(context.Background(), "u1", "ACME-001", mixed)
	if err != nil {
		t.Fatal(err)
	}
	if third.Accepted != 1 || third.Duplicated != 1 {
		t.Fatalf("混批 = %+v", third)
	}

	// last_seen_at 推进到本批最大采样时间。
	fw, err := svc.Firmware(context.Background(), "u1", "ACME-001")
	if err != nil {
		t.Fatal(err)
	}
	if fw.LastSeenAt == nil || *fw.LastSeenAt != now.Format(time.RFC3339) {
		t.Fatalf("last_seen_at = %v", fw.LastSeenAt)
	}
	if fw.FirmwareVersion != "1.2.3" {
		t.Fatalf("firmware = %q", fw.FirmwareVersion)
	}
}

func TestReportTelemetry_BatchTooLarge(t *testing.T) {
	repo := newMemRepo()
	svc := newTestService(repo)
	mustBind(t, svc, "u1", "ACME-001")

	now := fixedNow()
	items := make([]TelemetryInput, 0, MaxTelemetryBatch+1)
	for i := 0; i <= MaxTelemetryBatch; i++ {
		items = append(items, telemetryItem(fmt.Sprintf("m-%03d", i), "heart_rate", 70, now))
	}
	if _, err := svc.ReportTelemetry(context.Background(), "u1", "ACME-001", items); !errors.Is(err, ErrTelemetryBatchTooLarge) {
		t.Fatalf("want ErrTelemetryBatchTooLarge, got %v", err)
	}

	// 恰好到上限要放行。
	if _, err := svc.ReportTelemetry(context.Background(), "u1", "ACME-001", items[:MaxTelemetryBatch]); err != nil {
		t.Fatalf("上限内应通过: %v", err)
	}
}

func TestReportTelemetry_EmptyBatch(t *testing.T) {
	svc := newTestService(newMemRepo())
	mustBind(t, svc, "u1", "ACME-001")
	if _, err := svc.ReportTelemetry(context.Background(), "u1", "ACME-001", nil); !errors.Is(err, ErrTelemetryEmpty) {
		t.Fatalf("want ErrTelemetryEmpty, got %v", err)
	}
}

func TestReportTelemetry_InvalidItems(t *testing.T) {
	repo := newMemRepo()
	svc := newTestService(repo)
	mustBind(t, svc, "u1", "ACME-001")
	now := fixedNow()

	cases := []struct {
		name string
		item TelemetryInput
	}{
		{"metric 空", telemetryItem("m-1", "", 1, now)},
		{"metric 超长", telemetryItem("m-1", strings.Repeat("m", MaxMetricLen+1), 1, now)},
		{"metric 非法字符", telemetryItem("m-1", "heart rate", 1, now)},
		{"client_msg_id 空", telemetryItem("", "heart_rate", 1, now)},
		{"value NaN", telemetryItem("m-1", "heart_rate", math.NaN(), now)},
		{"value Inf", telemetryItem("m-1", "heart_rate", math.Inf(1), now)},
		{"recorded_at 缺失", telemetryItem("m-1", "heart_rate", 1, time.Time{})},
		{"recorded_at 过旧", telemetryItem("m-1", "heart_rate", 1, now.Add(-TelemetryMaxAge-time.Hour))},
		{"recorded_at 超前", telemetryItem("m-1", "heart_rate", 1, now.Add(TelemetryClockSkew+time.Minute))},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := svc.ReportTelemetry(context.Background(), "u1", "ACME-001", []TelemetryInput{tc.item}); !errors.Is(err, ErrTelemetryInvalid) {
				t.Fatalf("want ErrTelemetryInvalid, got %v", err)
			}
		})
	}
	if repo.telemetryCount() != 0 {
		t.Fatalf("校验失败的批次不应落库")
	}
}

// 未绑定 / 别人的 SN：一律 ErrDeviceNotFound（handler 转 404，不泄露归属）。
func TestReportTelemetry_NotBound(t *testing.T) {
	repo := newMemRepo()
	svc := newTestService(repo)
	mustBind(t, svc, "u1", "ACME-001")

	now := fixedNow()
	if _, err := svc.ReportTelemetry(context.Background(), "u2", "ACME-001",
		[]TelemetryInput{telemetryItem("m-1", "heart_rate", 70, now)}); !errors.Is(err, ErrDeviceNotFound) {
		t.Fatalf("别人的 SN 应 ErrDeviceNotFound, got %v", err)
	}
	if _, err := svc.ReportTelemetry(context.Background(), "u1", "ACME-999",
		[]TelemetryInput{telemetryItem("m-1", "heart_rate", 70, now)}); !errors.Is(err, ErrDeviceNotFound) {
		t.Fatalf("未绑定 SN 应 ErrDeviceNotFound, got %v", err)
	}
	if repo.telemetryCount() != 0 {
		t.Fatalf("越权上报不应落库")
	}
}

func TestFirmware_NotBound(t *testing.T) {
	svc := newTestService(newMemRepo())
	if _, err := svc.Firmware(context.Background(), "u1", "ACME-404"); !errors.Is(err, ErrDeviceNotFound) {
		t.Fatalf("want ErrDeviceNotFound, got %v", err)
	}
}

func TestMissingUserID(t *testing.T) {
	svc := newTestService(newMemRepo())
	if _, err := svc.ListDevices(context.Background(), " "); !errors.Is(err, ErrUserIDRequired) {
		t.Fatalf("ListDevices want ErrUserIDRequired, got %v", err)
	}
	if _, err := svc.Firmware(context.Background(), "", "ACME-001"); !errors.Is(err, ErrUserIDRequired) {
		t.Fatalf("Firmware want ErrUserIDRequired, got %v", err)
	}
}
