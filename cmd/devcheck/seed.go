package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	_ "image/jpeg"
	"os"
	"path/filepath"
	"strings"
	"time"

	"runjie-sofa-interface/internal/config"
	"runjie-sofa-interface/internal/domain"
	"runjie-sofa-interface/internal/storage"
)

func literal(value string) string { return "'" + strings.ReplaceAll(value, "'", "''") + "'" }
func jsonSQL(value any) string {
	data, err := json.Marshal(value)
	must(err)
	return literal(string(data)) + "::jsonb"
}

func generateSeed(ctx context.Context, c config.Config, files storage.Storage, assets, output string) string {
	now := time.Now().UTC().Truncate(time.Second)
	var sql strings.Builder
	sql.WriteString("-- 仅用于开发调试。图片是家居灵感示意/合成色样，不是真实客户案例或实物布料。\n-- 在 debug_db 执行；允许重复导入，不写入登录会话，不修改已有真实内容。\nBEGIN;\nSET LOCAL search_path = public;\n")
	for _, user := range []struct{ id, open, role string }{{"u_debug_customer", "dev-customer", "customer"}, {"u_debug_admin", "dev-sister", "admin"}} {
		fmt.Fprintf(&sql, "INSERT INTO rj_users(id,appid,openid,role) VALUES(%s,%s,%s,%s) ON CONFLICT DO NOTHING;\n", literal(user.id), literal(c.AppID), literal(user.open), literal(user.role))
	}
	owner := "(SELECT id FROM rj_users WHERE appid=" + literal(c.AppID) + " AND openid='dev-sister')"
	customer := "(SELECT id FROM rj_users WHERE appid=" + literal(c.AppID) + " AND openid='dev-customer')"
	settings := domain.DefaultSettings()
	settings.Phone = "19999999999"
	settings.ServiceArea = "调试服务区域，请与闰姐确认实际范围"
	fmt.Fprintf(&sql, "INSERT INTO rj_settings(id,data) VALUES(1,%s) ON CONFLICT(id) DO UPDATE SET data=jsonb_set(rj_settings.data,'{phone}','\"19999999999\"'::jsonb) WHERE COALESCE(rj_settings.data->>'phone','')='';\n", jsonSQL(settings))
	demoDir := filepath.Join(output, "debug-assets")
	must(os.MkdirAll(demoDir, 0755))
	fixtures := []struct {
		slug, kind, source, title, category, fabricCode, colorName string
		shade                                                      color.NRGBA
		available                                                  bool
	}{
		{"case-cream", "case", "hero-cream-v1.jpg", "【调试】奶油米色三人位", "三人", "", "米白", color.NRGBA{}, true},
		{"case-modern", "case", "hero-modern-v1.jpg", "【调试】蓝灰转角换新", "转角", "", "蓝灰", color.NRGBA{}, true},
		{"case-retro", "case", "hero-retro-v1.jpg", "【调试】焦糖色双人位", "双人", "", "焦糖", color.NRGBA{}, true},
		{"fabric-cream", "fabric", "", "【调试】暖米色织纹", "", "TEST-A01", "暖米色", color.NRGBA{R: 221, G: 211, B: 188, A: 255}, true},
		{"fabric-sage", "fabric", "", "【调试】苔绿织纹", "", "TEST-A02", "苔绿", color.NRGBA{R: 132, G: 151, B: 126, A: 255}, true},
		{"fabric-clay", "fabric", "", "【调试】陶土织纹（暂不可选）", "", "TEST-A03", "陶土橙", color.NRGBA{R: 192, G: 126, B: 94, A: 255}, false},
	}
	for i, f := range fixtures {
		var data []byte
		mime, ext := "image/png", "png"
		if f.source != "" {
			var err error
			data, err = os.ReadFile(filepath.Join(assets, f.source))
			must(err)
			mime, ext = "image/jpeg", "jpg"
		} else {
			data = swatch(f.shade)
		}
		name := f.slug + "." + ext
		must(os.WriteFile(filepath.Join(demoDir, name), data, 0644))
		key := "runjie-sofa/debug-fixtures/v1/" + name
		must(files.Put(ctx, key, mime, bytes.NewReader(data)))
		info, _, err := image.DecodeConfig(bytes.NewReader(data))
		must(err)
		mediaID := "m_debug_" + strings.ReplaceAll(f.slug, "-", "_")
		contentID := "c_debug_" + strings.ReplaceAll(f.slug, "-", "_")
		media := domain.Media{ID: mediaID, Purpose: f.kind, Key: key, MIME: mime, Size: int64(len(data)), Width: info.Width, Height: info.Height, CreatedAt: now}
		fmt.Fprintf(&sql, "INSERT INTO rj_media(id,owner_id,purpose,object_key,created_at,data) VALUES(%s,%s,%s,%s,%s,%s) ON CONFLICT DO NOTHING;\n", literal(mediaID), owner, literal(f.kind), literal(key), literal(now.Format(time.RFC3339)), jsonSQL(media))
		content := domain.Content{ID: contentID, Kind: f.kind, Title: f.title, Category: f.category, Description: "仅用于界面联调的示例素材，不是真实客户案例或实物布料，正式使用前请删除。", FabricCode: f.fabricCode, Color: f.colorName, Material: "调试示例，以实际实物沟通为准", Care: "测试清洗说明：实际洗护方式请咨询闰姐。", Available: f.available, Published: true, Sort: (i + 1) * 10, MediaIDs: []string{mediaID}, BeforeMediaIDs: []string{}, Images: []domain.Media{}, BeforeImages: []domain.Media{}, UpdatedAt: now}
		fmt.Fprintf(&sql, "INSERT INTO rj_content(id,kind,published,sort_order,updated_at,data) VALUES(%s,%s,true,%d,%s,%s) ON CONFLICT DO NOTHING;\n", literal(contentID), literal(f.kind), content.Sort, literal(now.Format(time.RFC3339)), jsonSQL(content))
	}
	for i, status := range []string{"pending", "quoted", "completed"} {
		created := now.Add(-time.Duration(i+1) * 24 * time.Hour)
		order := domain.Order{ID: "o_debug_" + status, RequestKey: "debug-seed-" + status, Name: "调试客户", Phone: "19999999999", Village: "联调测试村（示例）", SofaType: []string{"三人", "转角", "双人"}[i], Needs: "仅用于测试布局、记录筛选与报价确认的示例需求。", ReferenceID: "c_debug_case_cream", ReferenceTitle: "【调试】奶油米色三人位", MediaIDs: []string{}, Images: []domain.Media{}, Status: status, Version: 1, Quotes: []domain.Quote{}, Events: []domain.Event{{Status: "pending", Text: "调试示例：已收到需求", At: created}}, CreatedAt: created, UpdatedAt: now}
		if status != "pending" {
			quote := domain.Quote{ID: "q_debug_" + status, Version: 1, Items: []domain.QuoteItem{{Name: "测试材料费", Amount: 50000}, {Name: "测试制作费", Amount: 30000}}, Total: 80000, Scope: "三人位沙发套（测试）", Dimensions: "仅为联调示例，请勿按此尺寸制作", Fabric: "TEST-A01 暖米色", Pieces: "1套", DueDate: now.AddDate(0, 0, 14).Format("2006-01-02"), Delivery: "测试自取", CreatedAt: created.Add(time.Hour)}
			order.Version = 3
			order.Events = append(order.Events, domain.Event{Status: "discussing", Text: "调试示例：正在沟通", At: created.Add(30 * time.Minute)}, domain.Event{Status: "quoted", Text: "调试示例：请确认报价", At: quote.CreatedAt})
			if status == "completed" {
				confirmed := created.Add(2 * time.Hour)
				quote.ConfirmedAt = &confirmed
				order.Version = 7
				for n, next := range []string{"scheduled", "making", "ready", "completed"} {
					order.Events = append(order.Events, domain.Event{Status: next, Text: "调试示例：" + domain.StatusLabels[next], At: confirmed.Add(time.Duration(n) * time.Hour)})
				}
			}
			order.Quotes = []domain.Quote{quote}
		}
		fmt.Fprintf(&sql, "INSERT INTO rj_orders(id,user_id,request_key,status,version,created_at,data) VALUES(%s,%s,%s,%s,%d,%s,jsonb_set(%s,'{userId}',to_jsonb(%s))) ON CONFLICT DO NOTHING;\n", literal(order.ID), customer, literal(order.RequestKey), literal(status), order.Version, literal(created.Format(time.RFC3339)), jsonSQL(order), customer)
	}
	sql.WriteString("COMMIT;\n\n-- 导入后应看到 3 份调试案例、3 款布料和 3 条定制记录。\nSELECT id,kind,published FROM public.rj_content WHERE id LIKE 'c_debug_%' ORDER BY sort_order;\n")
	cleanup := "-- 只删除本次生成的固定调试记录；示例用户和店铺信息保留。\nBEGIN;\nDELETE FROM public.rj_orders WHERE id IN ('o_debug_pending','o_debug_quoted','o_debug_completed');\nDELETE FROM public.rj_content WHERE id IN ('c_debug_case_cream','c_debug_case_modern','c_debug_case_retro','c_debug_fabric_cream','c_debug_fabric_sage','c_debug_fabric_clay');\nDELETE FROM public.rj_media WHERE id IN ('m_debug_case_cream','m_debug_case_modern','m_debug_case_retro','m_debug_fabric_cream','m_debug_fabric_sage','m_debug_fabric_clay');\nCOMMIT;\n-- 需要清理 OSS 示例图时，仅删除 runjie-sofa/debug-fixtures/v1/ 下这 6 个对象。\n"
	must(os.WriteFile(filepath.Join(output, "debug-seed-cleanup.sql"), []byte(cleanup), 0644))
	return sql.String()
}
