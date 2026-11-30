package repo

import (
	"strings"
	"testing"
	"time"

	"agentflow/internal/credcrypt"
	"agentflow/internal/domain"
)

func TestWorkManagementConnectionAndMappings(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)

	conn := domain.ManagementConnection{
		ID: "conn-1", Name: "飞书需求表", Platform: domain.ManagementPlatformFeishuBitable,
		AppID: "cli_test", AppSecret: "app-secret", BaseAppToken: "bascn", TableID: "tbl-1", DefaultProjectID: "proj-1",
		Enabled: true,
	}
	if err := s.PutManagementConnection(conn); err != nil {
		t.Fatal(err)
	}
	got, ok := s.ManagementConnection("conn-1")
	if !ok || got.Name != conn.Name || got.BaseAppToken != conn.BaseAppToken || got.TableID != conn.TableID || !got.Enabled {
		t.Fatalf("connection round trip = %+v, ok=%v", got, ok)
	}
	if got.AppID != "cli_test" || !got.SecretConfigured || got.AppSecret != "" {
		t.Fatalf("connection credential view = %+v", got)
	}
	if secret, err := s.ManagementConnectionSecret("conn-1"); err != nil || secret != "app-secret" {
		t.Fatalf("opened secret = %q, %v", secret, err)
	}
	var raw managementConnectionRow
	if err := s.DB.Where("id = ?", "conn-1").Take(&raw).Error; err != nil {
		t.Fatal(err)
	}
	if !credcrypt.IsSealed(raw.AppSecret) || strings.Contains(string(raw.Payload), "app-secret") {
		t.Fatalf("secret must be sealed and absent from the payload: %q / %s", raw.AppSecret, raw.Payload)
	}
	// Editing another field without a new secret keeps the sealed value.
	conn.AppSecret = ""
	conn.Name = "飞书需求表 v2"
	if err := s.PutManagementConnection(conn); err != nil {
		t.Fatal(err)
	}
	if secret, err := s.ManagementConnectionSecret("conn-1"); err != nil || secret != "app-secret" {
		t.Fatalf("secret after edit = %q, %v", secret, err)
	}
	// A writeback pause and its visible reason survive the payload round trip.
	conn.WritebackPaused = true
	conn.WritebackPausedReason = "字段类型已变更"
	if err := s.PutManagementConnection(conn); err != nil {
		t.Fatal(err)
	}
	got, _ = s.ManagementConnection("conn-1")
	if !got.WritebackPaused || got.WritebackPausedReason != "字段类型已变更" {
		t.Fatalf("writeback pause round trip = %+v", got)
	}
	if list, err := s.ManagementConnections(); err != nil || len(list) != 1 || list[0].ID != "conn-1" {
		t.Fatalf("connections = %+v, %v", list, err)
	}

	mappings := []domain.ManagementFieldMapping{
		{ConnectionID: "conn-1", TableID: "tbl-1", Field: domain.WorkItemFieldBusinessKey, ExternalFieldName: "业务编号", ExternalFieldID: "fld-1", ExternalFieldType: "1"},
		{ConnectionID: "conn-1", TableID: "tbl-1", Field: domain.WorkItemFieldTitle, ExternalFieldName: "标题", ExternalFieldID: "fld-2", ExternalFieldType: "1"},
		{ConnectionID: "conn-1", TableID: "tbl-1", Field: domain.WorkItemFieldStatus, ExternalFieldName: "状态", ExternalFieldID: "fld-3", ExternalFieldType: "3"},
	}
	if err := s.PutManagementFieldMappings(mappings); err != nil {
		t.Fatal(err)
	}
	stored, err := s.ManagementFieldMappings("conn-1", "tbl-1")
	if err != nil || len(stored) != 3 {
		t.Fatalf("field mappings = %+v, %v", stored, err)
	}
	// Replacing the same (connection, table, field) updates instead of duplicating.
	mappings[0].ExternalFieldName = "需求编号"
	mappings[0].ExternalFieldID = "fld-9"
	if err := s.PutManagementFieldMappings(mappings); err != nil {
		t.Fatal(err)
	}
	stored, err = s.ManagementFieldMappings("conn-1", "tbl-1")
	if err != nil || len(stored) != 3 {
		t.Fatalf("field mappings after replace = %+v, %v", stored, err)
	}
	if stored[0].ExternalFieldName != "需求编号" || stored[0].ExternalFieldID != "fld-9" {
		t.Fatalf("field mapping not replaced: %+v", stored[0])
	}
	for _, item := range stored {
		if item.Field == domain.WorkItemFieldStatus && item.ExternalFieldType != "3" {
			t.Fatalf("field type not cached: %+v", item)
		}
	}
	// Invalid mapping sets are rejected before any write.
	invalid := []domain.ManagementFieldMapping{{ConnectionID: "conn-1", TableID: "tbl-1", Field: domain.WorkItemFieldTitle, ExternalFieldName: "标题"}}
	if err := s.PutManagementFieldMappings(invalid); err == nil {
		t.Fatal("invalid mapping set should be rejected")
	}

	statuses := []domain.ManagementStatusMapping{
		{ConnectionID: "conn-1", TableID: "tbl-1", ExternalStatus: "开发中", Action: domain.ManagementActionStartSOP, WorkflowID: "sop-1", AwaitingApproval: true},
		{ConnectionID: "conn-1", TableID: "tbl-1", ExternalStatus: "草稿", Action: domain.ManagementActionIgnore},
	}
	if err := s.PutManagementStatusMappings(statuses); err != nil {
		t.Fatal(err)
	}
	storedStatuses, err := s.ManagementStatusMappings("conn-1", "tbl-1")
	if err != nil || len(storedStatuses) != 2 {
		t.Fatalf("status mappings = %+v, %v", storedStatuses, err)
	}
	for _, item := range storedStatuses {
		if item.ExternalStatus == "开发中" && !item.AwaitingApproval {
			t.Fatalf("awaiting-approval marker lost: %+v", item)
		}
		if item.ExternalStatus == "草稿" && item.AwaitingApproval {
			t.Fatalf("awaiting-approval must default false: %+v", item)
		}
	}
	statuses[1].Action = domain.ManagementActionPause
	if err := s.PutManagementStatusMappings(statuses); err != nil {
		t.Fatal(err)
	}
	storedStatuses, _ = s.ManagementStatusMappings("conn-1", "tbl-1")
	for _, item := range storedStatuses {
		if item.ExternalStatus == "草稿" && item.Action != domain.ManagementActionPause {
			t.Fatalf("status mapping not replaced: %+v", item)
		}
	}
	if err := s.PutManagementStatusMappings([]domain.ManagementStatusMapping{{ConnectionID: "conn-1", TableID: "tbl-1", ExternalStatus: "x", Action: domain.ManagementActionStartSOP}}); err == nil {
		t.Fatal("status mapping without workflow should be rejected")
	}
}

func TestWorkManagementEventInboxDeduplicatesByEventID(t *testing.T) {
	s, err := OpenTest()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)

	now := time.Now().UTC().Truncate(time.Second)
	event := domain.WorkManagementEvent{
		EventID: "evt-1", ConnectionID: "conn-1", TableID: "tbl-1", RecordID: "rec-1",
		Action: domain.ManagementEventRecordEdited, Status: domain.ManagementEventPending,
		Payload: []byte(`{"recordId":"rec-1"}`), ReceivedAt: now,
	}
	created, err := s.RecordWorkManagementEvent(event)
	if err != nil || !created {
		t.Fatalf("first event: created=%v err=%v", created, err)
	}
	created, err = s.RecordWorkManagementEvent(event)
	if err != nil || created {
		t.Fatalf("duplicate event must be deduplicated: created=%v err=%v", created, err)
	}
	if list, err := s.WorkManagementEventsByStatus(domain.ManagementEventPending, 10); err != nil || len(list) != 1 {
		t.Fatalf("pending events = %+v, %v", list, err)
	}
	stored, ok := s.WorkManagementEventByEventID("evt-1")
	if !ok || stored.RecordID != "rec-1" || stored.Action != domain.ManagementEventRecordEdited {
		t.Fatalf("event round trip = %+v, ok=%v", stored, ok)
	}
	if strings.TrimSpace(stored.ID) == "" {
		t.Fatal("stored event needs a local id")
	}

	stored.Status = domain.ManagementEventProcessed
	stored.ProcessedAt = now.Add(time.Second)
	stored.Attempts = 1
	if err := s.UpdateWorkManagementEvent(stored); err != nil {
		t.Fatal(err)
	}
	if list, _ := s.WorkManagementEventsByStatus(domain.ManagementEventPending, 10); len(list) != 0 {
		t.Fatalf("processed event still pending: %+v", list)
	}
	updated, _ := s.WorkManagementEventByEventID("evt-1")
	if updated.Status != domain.ManagementEventProcessed || updated.Attempts != 1 {
		t.Fatalf("event not updated: %+v", updated)
	}

	if _, err := s.RecordWorkManagementEvent(domain.WorkManagementEvent{EventID: "", ConnectionID: "c", Action: domain.ManagementEventRecordEdited, Status: domain.ManagementEventPending}); err == nil {
		t.Fatal("event without event id should be rejected")
	}
}
