-- 只删除本次生成的固定调试记录；示例用户和店铺信息保留。
BEGIN;
DELETE FROM public.rj_orders WHERE id IN ('o_debug_pending','o_debug_quoted','o_debug_completed');
DELETE FROM public.rj_content WHERE id IN ('c_debug_case_cream','c_debug_case_modern','c_debug_case_retro','c_debug_fabric_cream','c_debug_fabric_sage','c_debug_fabric_clay');
DELETE FROM public.rj_media WHERE id IN ('m_debug_case_cream','m_debug_case_modern','m_debug_case_retro','m_debug_fabric_cream','m_debug_fabric_sage','m_debug_fabric_clay');
COMMIT;
-- 需要清理 OSS 示例图时，仅删除 runjie-sofa/debug-fixtures/v1/ 下这 6 个对象。
