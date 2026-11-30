package httpapi

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"agentflow/internal/domain"
	"agentflow/internal/repo"
	"agentflow/internal/workmanagement"

	"github.com/gin-gonic/gin"
)

// workManagementHandlers owns Management Connection configuration: CRUD,
// self-check, field/status mappings and the manual-sync entry point. Event
// intake, projection and reconciliation live in the Work Management service.
type workManagementHandlers struct {
	*deps
	adapter  *workmanagement.FeishuAdapter
	service  *workmanagement.Service
	longConn *workmanagement.LongConnectionManager
}

// startLongConnections runs the Bitable event listener on the connection's own
// credentials. It is skipped for an App ID that an enabled notification Bot
// already keeps connected.
func (h *workManagementHandlers) startLongConnections(ctx context.Context) {
	if h == nil || h.service == nil {
		return
	}
	h.longConn = workmanagement.NewLongConnectionManager(workmanagement.LongConnectionOptions{
		Connections:    h.repo.ManagementConnections,
		Credentials:    managementConnectionCredentials(h.repo),
		RegisterEvents: h.service.RegisterFeishuEvents,
		SharedAppIDs: func() (map[string]struct{}, error) {
			bots, err := h.repo.InteractiveNotificationBots()
			if err != nil {
				return nil, err
			}
			out := map[string]struct{}{}
			for _, bot := range bots {
				if bot.ChannelKind() != domain.BotChannelFeishu {
					continue
				}
				if appID := strings.TrimSpace(bot.BotID); appID != "" {
					out[appID] = struct{}{}
				}
			}
			return out, nil
		},
		BaseURL: strings.TrimSpace(os.Getenv("AGENTFLOW_FEISHU_BASE_URL")),
		Logf:    log.Printf,
	})
	h.longConn.Start(ctx)
}

// newFeishuWorkManagementAdapter binds the Feishu adapter to the Management
// Connection's own sealed application credentials. The legacy Bot reference is
// read only when an older connection has not been re-saved yet.
func newFeishuWorkManagementAdapter(s *repo.Store) *workmanagement.FeishuAdapter {
	return workmanagement.NewFeishuAdapter(workmanagement.AdapterOptions{
		BaseURL:     strings.TrimSpace(os.Getenv("AGENTFLOW_FEISHU_BASE_URL")),
		Mappings:    s,
		Credentials: managementConnectionCredentials(s),
	})
}

func managementConnectionCredentials(s *repo.Store) workmanagement.CredentialSource {
	return func(_ context.Context, conn domain.ManagementConnection) (string, string, error) {
		if strings.TrimSpace(conn.AppID) != "" {
			secret, err := s.ManagementConnectionSecret(conn.ID)
			if err != nil {
				return "", "", err
			}
			if strings.TrimSpace(secret) == "" {
				return "", "", errors.New("飞书应用凭证不可用，请重新填写 App Secret")
			}
			return conn.AppID, secret, nil
		}
		if strings.TrimSpace(conn.BotID) == "" {
			return "", "", errors.New("连接未配置飞书应用，请填写 App ID 和 App Secret")
		}
		bot, err := s.NotificationBot(conn.BotID)
		if err != nil {
			return "", "", errors.New("关联的飞书应用记录不存在")
		}
		if bot.ChannelKind() != domain.BotChannelFeishu {
			return "", "", errors.New("关联的应用记录不是飞书渠道")
		}
		secret, err := s.BotCredential(conn.BotID)
		if err != nil || strings.TrimSpace(secret) == "" {
			return "", "", errors.New("飞书应用凭证不可用，请重新填写 App Secret")
		}
		return bot.BotID, secret, nil
	}
}

func (h *workManagementHandlers) register(g *gin.Engine) {
	g.GET("/api/work-management/connections", h.connections)
	g.PUT("/api/work-management/connections", h.connections)
	g.POST("/api/work-management/connections", h.connections)
	g.GET("/api/work-management/connections/:id", h.connection)
	g.DELETE("/api/work-management/connections/:id", h.connection)
	g.POST("/api/work-management/connections/:id/verify", h.verify)
	g.POST("/api/work-management/connections/:id/sync", h.syncNow)
	g.GET("/api/work-management/connections/:id/field-mappings", h.fieldMappings)
	g.PUT("/api/work-management/connections/:id/field-mappings", h.fieldMappings)
	g.GET("/api/work-management/connections/:id/fields/preview", h.fieldProvisionPreview)
	g.POST("/api/work-management/connections/:id/fields/provision", h.fieldProvision)
	g.GET("/api/work-management/connections/:id/status-mappings", h.statusMappings)
	g.PUT("/api/work-management/connections/:id/status-mappings", h.statusMappings)
}

type workManagementConnectionInput struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Platform string `json:"platform"`
	AppID    string `json:"appId"`
	// AppSecret is write-only. An empty value keeps the stored secret.
	AppSecret string `json:"appSecret"`
	// BotID is accepted only for legacy connections that referenced a
	// notification Bot; new connections must carry their own credentials.
	BotID            string `json:"botId"`
	BaseAppToken     string `json:"baseAppToken"`
	TableID          string `json:"tableId"`
	DefaultProjectID string `json:"defaultProjectId"`
	AllowWriteback   bool   `json:"allowWriteback"`
	Enabled          bool   `json:"enabled"`
}

func (h *workManagementHandlers) connections(c *gin.Context) {
	switch c.Request.Method {
	case http.MethodGet:
		if !h.isPlatformAdmin(c.Request) {
			c.JSON(http.StatusForbidden, gin.H{"error": "只有平台管理员可以查看外部工作事项连接"})
			return
		}
		connections, err := h.repo.ManagementConnections()
		if err != nil {
			respond(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"connections": connections})
	case http.MethodPut, http.MethodPost:
		if !h.platformAdminWrite(c) {
			return
		}
		h.saveConnection(c)
	default:
		c.JSON(http.StatusMethodNotAllowed, gin.H{"error": "method not allowed"})
	}
}

func (h *workManagementHandlers) saveConnection(c *gin.Context) {
	var input workManagementConnectionInput
	if !decode(c, &input) {
		return
	}
	input.Name = strings.TrimSpace(input.Name)
	input.Platform = strings.TrimSpace(input.Platform)
	input.AppID = strings.TrimSpace(input.AppID)
	input.AppSecret = strings.TrimSpace(input.AppSecret)
	input.BotID = strings.TrimSpace(input.BotID)
	input.BaseAppToken = strings.TrimSpace(input.BaseAppToken)
	input.TableID = strings.TrimSpace(input.TableID)
	input.DefaultProjectID = strings.TrimSpace(input.DefaultProjectID)
	if input.Platform == "" {
		input.Platform = domain.ManagementPlatformFeishuBitable
	}
	if input.Platform != domain.ManagementPlatformFeishuBitable {
		c.JSON(http.StatusBadRequest, gin.H{"error": "首期仅支持飞书多维表格连接"})
		return
	}
	if _, ok := h.repo.Project(input.DefaultProjectID); !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": "默认项目不存在"})
		return
	}
	conn := domain.ManagementConnection{
		ID:               strings.TrimSpace(input.ID),
		Name:             input.Name,
		Platform:         input.Platform,
		AppID:            input.AppID,
		AppSecret:        input.AppSecret,
		BotID:            input.BotID,
		BaseAppToken:     input.BaseAppToken,
		TableID:          input.TableID,
		DefaultProjectID: input.DefaultProjectID,
		AllowWriteback:   input.AllowWriteback,
		Enabled:          input.Enabled,
	}
	if conn.ID == "" {
		conn.ID = "wm-" + randomID()
	}
	existing, isUpdate := h.repo.ManagementConnection(conn.ID)
	if isUpdate {
		conn.CreatedAt = existing.CreatedAt
		// Keep the legacy reference until the connection is re-saved with its
		// own App ID and App Secret.
		if conn.BotID == "" && conn.AppID == "" {
			conn.BotID = existing.BotID
		}
		if conn.AppID != "" {
			conn.BotID = ""
		}
		if err := validateConnectionCredentials(conn, existing, isUpdate); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		if sameWorkManagementTarget(existing, conn) && conn.AppSecret == "" {
			conn.Readiness = existing.Readiness
			conn.SyncCursor = existing.SyncCursor
		} else {
			conn.Readiness = domain.ManagementConnectionReadiness{
				State:     domain.ManagementReadinessUnknown,
				Message:   "连接配置已变更，请重新执行连接自检",
				CheckedAt: time.Now().UTC(),
			}
		}
	} else if others, err := h.repo.ManagementConnections(); err != nil {
		respond(c, err)
		return
	} else if len(others) > 0 {
		// First phase is deliberately single-connection: one base, one table.
		c.JSON(http.StatusConflict, gin.H{"error": "首期只支持一个外部工作事项连接，请编辑现有连接"})
		return
	} else if err := validateConnectionCredentials(conn, domain.ManagementConnection{}, false); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := conn.Validate(); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := h.repo.PutManagementConnection(conn); err != nil {
		if errors.Is(err, repo.ErrCredentialKeyMissing) {
			c.JSON(http.StatusServiceUnavailable, gin.H{
				"error": "平台未配置凭据加密密钥，暂时无法保存 App Secret，请联系管理员",
				"code":  "credential_key_missing",
			})
			return
		}
		respond(c, err)
		return
	}
	stored, _ := h.repo.ManagementConnection(conn.ID)
	if h.longConn != nil {
		// Reconnecting must not hold the save request.
		go h.longConn.Sync()
	}
	c.JSON(http.StatusOK, gin.H{"connection": stored})
}

// validateConnectionCredentials enforces the write rules for connection-owned
// application credentials. An older connection may still rely on its legacy
// BotID reference, but a new or re-keyed App ID always needs a secret this
// request or from the stored ciphertext.
func validateConnectionCredentials(conn, existing domain.ManagementConnection, isUpdate bool) error {
	if strings.TrimSpace(conn.AppID) == "" {
		if strings.TrimSpace(conn.BotID) == "" {
			return errors.New("连接必须配置飞书应用 App ID 和 App Secret")
		}
		return nil
	}
	if strings.TrimSpace(conn.AppSecret) != "" {
		return nil
	}
	if isUpdate && existing.SecretConfigured && strings.TrimSpace(existing.AppID) == strings.TrimSpace(conn.AppID) {
		return nil
	}
	return errors.New("首次配置该 App ID 时必须填写 App Secret")
}

func sameWorkManagementTarget(a, b domain.ManagementConnection) bool {
	return strings.TrimSpace(a.AppID) == strings.TrimSpace(b.AppID) &&
		strings.TrimSpace(a.BotID) == strings.TrimSpace(b.BotID) &&
		strings.TrimSpace(a.BaseAppToken) == strings.TrimSpace(b.BaseAppToken) &&
		strings.TrimSpace(a.TableID) == strings.TrimSpace(b.TableID)
}

func (h *workManagementHandlers) connection(c *gin.Context) {
	id := strings.TrimSpace(c.Param("id"))
	switch c.Request.Method {
	case http.MethodGet:
		if !h.isPlatformAdmin(c.Request) {
			c.JSON(http.StatusForbidden, gin.H{"error": "只有平台管理员可以查看外部工作事项连接"})
			return
		}
		conn, ok := h.loadConnection(c)
		if !ok {
			return
		}
		fields, err := h.repo.ManagementFieldMappings(conn.ID, conn.TableID)
		if err != nil {
			respond(c, err)
			return
		}
		statuses, err := h.repo.ManagementStatusMappings(conn.ID, conn.TableID)
		if err != nil {
			respond(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"connection": conn, "fieldMappings": fields, "statusMappings": statuses})
	case http.MethodDelete:
		if !h.platformAdminWrite(c) {
			return
		}
		if _, ok := h.repo.ManagementConnection(id); !ok {
			c.JSON(http.StatusNotFound, gin.H{"error": "连接不存在"})
			return
		}
		if err := h.repo.DeleteManagementConnection(id); err != nil {
			respond(c, err)
			return
		}
		if h.longConn != nil {
			go h.longConn.Stop(id)
		}
		c.JSON(http.StatusOK, gin.H{"ok": true})
	default:
		c.JSON(http.StatusMethodNotAllowed, gin.H{"error": "method not allowed"})
	}
}

func (h *workManagementHandlers) verify(c *gin.Context) {
	if !h.platformAdminWrite(c) {
		return
	}
	conn, ok := h.loadConnection(c)
	if !ok {
		return
	}
	readiness, resolved, ok := h.checkConnection(c, conn)
	if !ok {
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "readiness": readiness, "fieldMappings": resolved})
}

func (h *workManagementHandlers) syncNow(c *gin.Context) {
	if !h.platformAdminWrite(c) {
		return
	}
	conn, ok := h.loadConnection(c)
	if !ok {
		return
	}
	if !conn.Enabled {
		c.JSON(http.StatusConflict, gin.H{"error": "连接未启用，无法同步"})
		return
	}
	mappings, err := h.repo.ManagementFieldMappings(conn.ID, conn.TableID)
	if err != nil {
		respond(c, err)
		return
	}
	if len(mappings) == 0 {
		c.JSON(http.StatusConflict, gin.H{"error": "尚未初始化表结构，请先在系统配置中识别并确认规范字段"})
		return
	}
	if err := domain.ValidateManagementFieldMappings(mappings); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	readiness, _, ok := h.checkConnection(c, conn)
	if !ok {
		return
	}
	if h.service == nil {
		c.JSON(http.StatusOK, gin.H{
			"ok": true, "accepted": true, "readiness": readiness,
			"message": "连接校验通过；同步服务未启用",
		})
		return
	}
	stored, _ := h.repo.ManagementConnection(conn.ID)
	summary, err := h.service.SyncNow(c.Request.Context(), stored)
	if err != nil {
		c.JSON(workManagementErrorStatus(err), gin.H{"error": workmanagement.UserMessage(err), "readiness": readiness, "sync": summary})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"ok": true, "accepted": true, "readiness": readiness, "sync": summary,
		"message": "同步完成",
	})
}

func (h *workManagementHandlers) checkConnection(c *gin.Context, conn domain.ManagementConnection) (domain.ManagementConnectionReadiness, []domain.ManagementFieldMapping, bool) {
	readiness, resolved, err := h.adapter.ValidateAndResolve(c.Request.Context(), conn)
	conn.Readiness = readiness
	if err == nil && len(resolved) > 0 {
		if saveErr := h.repo.PutManagementFieldMappings(resolved); saveErr != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "保存字段 ID 缓存失败"})
			return readiness, nil, false
		}
	}
	if err == nil && h.service != nil {
		// Feishu events are subscribed per file. A failure means the
		// application is not an administrator of the Bitable, which must be
		// visible as not-ready instead of silently missing events.
		if subErr := h.service.EnsureSubscription(c.Request.Context(), conn); subErr != nil {
			readiness = domain.ManagementConnectionReadiness{
				State: domain.ManagementReadinessNotReady, Message: workmanagement.UserMessage(subErr), CheckedAt: time.Now().UTC(),
			}
			conn.Readiness = readiness
			_ = h.repo.PutManagementConnection(conn)
			c.JSON(workManagementErrorStatus(subErr), gin.H{"error": workmanagement.UserMessage(subErr), "readiness": readiness})
			return readiness, nil, false
		}
	}
	if putErr := h.repo.PutManagementConnection(conn); putErr != nil {
		respond(c, putErr)
		return readiness, nil, false
	}
	if err != nil {
		c.JSON(workManagementErrorStatus(err), gin.H{"error": workmanagement.UserMessage(err), "readiness": readiness})
		return readiness, nil, false
	}
	return readiness, resolved, true
}

func (h *workManagementHandlers) fieldMappings(c *gin.Context) {
	switch c.Request.Method {
	case http.MethodGet:
		if !h.isPlatformAdmin(c.Request) {
			c.JSON(http.StatusForbidden, gin.H{"error": "只有平台管理员可以查看字段映射"})
			return
		}
		conn, ok := h.loadConnection(c)
		if !ok {
			return
		}
		mappings, err := h.repo.ManagementFieldMappings(conn.ID, conn.TableID)
		if err != nil {
			respond(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"fieldMappings": mappings})
	case http.MethodPut:
		if !h.platformAdminWrite(c) {
			return
		}
		conn, ok := h.loadConnection(c)
		if !ok {
			return
		}
		var input struct {
			FieldMappings []domain.ManagementFieldMapping `json:"fieldMappings"`
		}
		if !decode(c, &input) {
			return
		}
		for i := range input.FieldMappings {
			input.FieldMappings[i].ConnectionID = conn.ID
			input.FieldMappings[i].TableID = conn.TableID
		}
		if err := h.repo.PutManagementFieldMappings(input.FieldMappings); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		// Saving the field mapping is the administrator's explicit repair after
		// a field type change. Resume automatic writeback; a later type change
		// pauses it again.
		if conn.WritebackPaused {
			conn.WritebackPaused = false
			conn.WritebackPausedReason = ""
			conn.Readiness = domain.ManagementConnectionReadiness{
				State: domain.ManagementReadinessUnknown, Message: "字段映射已重新保存，请重新执行连接自检", CheckedAt: time.Now().UTC(),
			}
			_ = h.repo.PutManagementConnection(conn)
		}
		stored, err := h.repo.ManagementFieldMappings(conn.ID, conn.TableID)
		if err != nil {
			respond(c, err)
			return
		}
		response := gin.H{"ok": true, "fieldMappings": stored}
		if resolved, err := h.adapter.ResolveFieldMappings(c.Request.Context(), conn); err != nil {
			response["warning"] = workmanagement.UserMessage(err)
		} else if err := h.repo.PutManagementFieldMappings(resolved); err == nil {
			response["fieldMappings"] = resolved
		}
		c.JSON(http.StatusOK, response)
	default:
		c.JSON(http.StatusMethodNotAllowed, gin.H{"error": "method not allowed"})
	}
}

func (h *workManagementHandlers) fieldProvisionPreview(c *gin.Context) {
	if !h.isPlatformAdmin(c.Request) {
		c.JSON(http.StatusForbidden, gin.H{"error": "只有平台管理员可以查看表结构"})
		return
	}
	conn, ok := h.loadConnection(c)
	if !ok {
		return
	}
	fields, err := h.adapter.PreviewFieldProvisioning(c.Request.Context(), conn)
	if err != nil {
		c.JSON(workManagementErrorStatus(err), gin.H{"error": workmanagement.UserMessage(err)})
		return
	}
	needs := false
	for _, field := range fields {
		if field.Status == domain.ManagementFieldProvisionCreate {
			needs = true
			break
		}
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "fields": fields, "needsProvisioning": needs})
}

func (h *workManagementHandlers) fieldProvision(c *gin.Context) {
	if !h.platformAdminWrite(c) {
		return
	}
	conn, ok := h.loadConnection(c)
	if !ok {
		return
	}
	mappings, err := h.adapter.ProvisionFields(c.Request.Context(), conn)
	if err != nil {
		c.JSON(workManagementErrorStatus(err), gin.H{"error": workmanagement.UserMessage(err)})
		return
	}
	if err := h.repo.PutManagementFieldMappings(mappings); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	conn.Readiness = domain.ManagementConnectionReadiness{
		State:     domain.ManagementReadinessUnknown,
		Message:   "表结构已初始化，请重新执行连接自检",
		CheckedAt: time.Now().UTC(),
	}
	if err := h.repo.PutManagementConnection(conn); err != nil {
		respond(c, err)
		return
	}
	fields, previewErr := h.adapter.PreviewFieldProvisioning(c.Request.Context(), conn)
	response := gin.H{
		"ok":            true,
		"fieldMappings": mappings,
		"message":       "表结构已初始化",
	}
	if previewErr == nil {
		response["fields"] = fields
	}
	c.JSON(http.StatusOK, response)
}

func (h *workManagementHandlers) statusMappings(c *gin.Context) {
	switch c.Request.Method {
	case http.MethodGet:
		if !h.isPlatformAdmin(c.Request) {
			c.JSON(http.StatusForbidden, gin.H{"error": "只有平台管理员可以查看状态映射"})
			return
		}
		conn, ok := h.loadConnection(c)
		if !ok {
			return
		}
		mappings, err := h.repo.ManagementStatusMappings(conn.ID, conn.TableID)
		if err != nil {
			respond(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"statusMappings": mappings})
	case http.MethodPut:
		if !h.platformAdminWrite(c) {
			return
		}
		conn, ok := h.loadConnection(c)
		if !ok {
			return
		}
		var input struct {
			StatusMappings []domain.ManagementStatusMapping `json:"statusMappings"`
		}
		if !decode(c, &input) {
			return
		}
		for i := range input.StatusMappings {
			input.StatusMappings[i].ConnectionID = conn.ID
			input.StatusMappings[i].TableID = conn.TableID
		}
		if err := h.repo.PutManagementStatusMappings(input.StatusMappings); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		stored, err := h.repo.ManagementStatusMappings(conn.ID, conn.TableID)
		if err != nil {
			respond(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"ok": true, "statusMappings": stored})
	default:
		c.JSON(http.StatusMethodNotAllowed, gin.H{"error": "method not allowed"})
	}
}

func (h *workManagementHandlers) loadConnection(c *gin.Context) (domain.ManagementConnection, bool) {
	conn, ok := h.repo.ManagementConnection(strings.TrimSpace(c.Param("id")))
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": "连接不存在"})
		return domain.ManagementConnection{}, false
	}
	return conn, true
}

func workManagementErrorStatus(err error) int {
	switch {
	case errors.Is(err, workmanagement.ErrCredentialsUnavailable),
		errors.Is(err, workmanagement.ErrFeishuUnavailable),
		errors.Is(err, workmanagement.ErrFeishuRateLimited):
		return http.StatusBadGateway
	case errors.Is(err, workmanagement.ErrFeishuPermission):
		return http.StatusForbidden
	case errors.Is(err, workmanagement.ErrRecordNotFound):
		return http.StatusNotFound
	case errors.Is(err, workmanagement.ErrReadOnlyTable),
		errors.Is(err, workmanagement.ErrWritebackDisabled):
		return http.StatusConflict
	default:
		return http.StatusBadRequest
	}
}
