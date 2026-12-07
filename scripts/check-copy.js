#!/usr/bin/env node
// 界面文案检查：可见文本只允许标签、数值与操作动词。
//
// 检查的对象是**所有会到达屏幕的中文字符串**，而不是只有 JSX 文本节点。
// 只扫 JSX 文本会漏掉通过对象属性渲染的说明句，例如页面副标题
// {currentNav.desc} —— 那种写法在 JSX 里只是一个表达式，不含中文。
const fs = require("fs");
const path = require("path");

const webDir = path.join(__dirname, "..", "web", "src");
const allowlistPath = path.join(__dirname, "copy-allowlist.txt");

// 人工审阅过的可见文本：标签、数值旁的说明、空状态、加载提示与操作反馈。
//
// 这些文本逐条看过，都不是解释；解释性句子不在此列。
const ALLOWLIST = new Set(
  fs
    .readFileSync(allowlistPath, "utf8")
    .split("\n")
    .filter((line) => line && !line.startsWith("#"))
    .map((line) => line.trim()),
);

// 允许的可见文本：操作动词、状态名、字段名。
const ALLOW = [
  "刷新", "复制", "删除", "编辑", "新建", "保存", "取消", "确认", "重试", "查询",
  "下载", "导出", "导入", "校验", "重载", "探活", "清空", "添加", "移除", "启用", "禁用",
  "关闭", "打开", "返回", "筛选", "搜索", "展开", "收起", "查看", "对比", "申请", "配置",
];

// 可见文本里允许的短句（错误提示、空状态、确认语）。
//
// 这些是**精确匹配**，不是子串包含：用子串包含会让任何一句带「成功」
// 或「失败」的解释句整句通过检查，规则就形同虚设。
const ALLOW_PHRASES = new Set([
  "无匹配请求", "无请求", "无令牌", "无异常", "无渠道", "无数据", "无产出", "无任务",
  "无结果", "未找到", "失败", "成功", "取消", "错误", "无效", "缺少", "不能为空", "不能",
  "已保存", "已复制", "已删除", "已更新", "已创建", "已启用", "已禁用", "已清空", "已重置",
  "已加载", "已刷新", "已撤销", "不存在", "已过期", "已受理",
  "请求中", "加载中", "保存中", "提交中", "检测中", "模拟计算中", "校验中",
]);

// 一定不会到达屏幕的属性：样式类名、接口路径、字段键、颜色、图标名。
const INVISIBLE_ATTRS = [
  "className", "class", "id", "key", "name", "type", "variant", "tone", "size",
  "color", "href", "src", "path", "url", "method", "icon", "role", "scope",
  "hash", "driver", "provider", "endpoint", "field", "column", "bucket",
  "unit", "currency", "format", "placeholder", "aria-label",
  "data-testid", "keyName", "storageKey",
];

// 去掉注释与 import，剩下的都是可能渲染的代码。
function stripNoise(source) {
  let s = source
    .replace(/\/\*[\s\S]*?\*\//g, (m) => m.replace(/[^\n]/g, " "))
    .replace(/(^|[^:])\/\/[^\n]*/g, (m, p1) => p1 + " ".repeat(m.length - p1.length));
  s = s.replace(/import[\s\S]*?from\s+"[^"]*";/g, (m) => m.replace(/[^\n]/g, " "));
  return s;
}

// 收集一个文件里所有带中文的字符串字面量。
function chineseStrings(source) {
  const out = [];
  // 双引号与单引号字符串，以及模板字面量的静态部分。
  const re = /"([^"\\]*(?:\\.[^"\\]*)*)"|'([^'\\]*(?:\\.[^'\\]*)*)'|`([^`\\]*(?:\\.[^`\\]*)*)`/g;
  let m;
  while ((m = re.exec(source)) !== null) {
    const text = m[1] ?? m[2] ?? m[3] ?? "";
    if (!/[\u4e00-\u9fff]/.test(text)) continue;
    // 属性值里的中文：如果该属性名在可见白名单之外，多半是 className 之类。
    const before = source.slice(Math.max(0, m.index - 80), m.index);
    const attrMatch = before.match(/([A-Za-z_][A-Za-z0-9_]*)\s*=\s*$/);
    const attrName = attrMatch ? attrMatch[1] : "";
    out.push({ text, index: m.index, attrName });
  }

  // JSX 文本节点：不在引号里，因此上一遍扫不到。
  //
  // <p>未归入项目的密钥可随时移入</p> 里的中文不在任何字符串字面量中，
  // 只扫字面量会把它整段漏掉。
  const jsxRe = />([^<>{}]+)</g;
  while ((m = jsxRe.exec(source)) !== null) {
    const text = m[1].trim();
    if (!text || !/[\u4e00-\u9fff]/.test(text)) continue;
    out.push({ text, index: m.index, attrName: "" });
  }
  // 表达式里的字符串字面量（作为子节点出现的）。
  const exprRe = />\{`([^`]*)`\}</g;
  while ((m = exprRe.exec(source)) !== null) {
    const text = m[1].trim();
    if (!text || !/[\u4e00-\u9fff]/.test(text)) continue;
    out.push({ text, index: m.index, attrName: "" });
  }
  return out;
}

// 判定是否属于解释性长句。
//
// 阈值是 8 个汉字而不是更多：规则是「界面只保留标签、数值与操作动词」，
// 一句 8 字的解释同样不该出现在界面上。真正的标签通常在 4 字以内，
// 而「未归入项目的密钥可随时移入」这样的说明句有 8 字。
function isExplanatory(text) {
  const trimmed = text.trim();
  if (ALLOWLIST.has(trimmed)) return false;
  if (ALLOW_PHRASES.has(trimmed)) return false;
  const cjk = (trimmed.match(/[\u4e00-\u9fff]/g) || []).length;
  if (cjk < 8) return false;
  // 全部由允许词构成的不算。
  const stripped = trimmed.replace(/[\u4e00-\u9fff]/g, "");
  if (stripped.trim() === "") {
    const words = trimmed.match(/[\u4e00-\u9fff]+/g) || [];
    if (words.every((w) => ALLOW.includes(w))) return false;
  }
  return true;
}

// 判断这是操作反馈而不是解释。
//
// 确认框与错误提示是操作的一部分：它们回答「会发生什么」，而不是
// 「这个东西是什么」。
function isFeedback(text) {
  if (text.includes("确定要") || text.includes("确定删除")) return true;
  if (text.includes("\\n\\n")) return true;
  if (/[？?]$/.test(text.trim())) return true;
  if (text.includes("请填写") || text.includes("必须")) return true;
  return false;
}

const SKIP_FILES = new Set([
  // 按需解释字典（仅在用户点击/悬停 HelpTip 时披露，不常驻主屏）
  "helpRegistry.ts",
  // 调试台本地模拟工具返回数据
  path.join("playground", "tools.ts"),
]);

function collectSourceFiles(dir, rel = "") {
  const out = [];
  for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
    const nextRel = rel ? path.join(rel, entry.name) : entry.name;
    if (entry.isDirectory()) {
      out.push(...collectSourceFiles(path.join(dir, entry.name), nextRel));
    } else if (entry.name.endsWith(".tsx") || entry.name.endsWith(".ts")) {
      if (!SKIP_FILES.has(nextRel)) out.push(nextRel);
    }
  }
  return out;
}

const files = collectSourceFiles(webDir);
let problems = [];
let totalCjk = 0;

for (const file of files) {
  const raw = fs.readFileSync(path.join(webDir, file), "utf8");
  totalCjk += (raw.match(/[\u4e00-\u9fff]/g) || []).length;
  const source = stripNoise(raw);
  for (const { text, index, attrName } of chineseStrings(source)) {
    // 属性值里的中文只在属性名未知时保留：className 之类的肯定不显示。
    if (attrName && INVISIBLE_ATTRS.includes(attrName)) continue;
    if (isFeedback(text)) continue;
    if (!isExplanatory(text)) continue;
    const line = raw.slice(0, index).split("\n").length;
    problems.push(`${file}:${line}${attrName ? " [" + attrName + "]" : ""}  ${text}`);
  }
}

console.log(`扫描 ${files.length} 个文件，汉字总数 ${totalCjk}`);
if (problems.length === 0) {
  console.log("未发现解释性可见文本");
  process.exit(0);
}
console.log(`\n发现 ${problems.length} 处解释性可见文本：`);
for (const p of problems) console.log("  " + p);
process.exit(1);
