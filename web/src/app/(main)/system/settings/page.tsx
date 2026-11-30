"use client";

import { useI18n } from "@/lib/i18n";

import * as React from "react";

import { CpuIcon, FlaskConicalIcon, KeyboardIcon, RadioTowerIcon, SearchIcon, ShieldAlertIcon } from "lucide-react";
import { toast } from "sonner";

import { Button } from "@/components/ui/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { api } from "@/lib/api";
import { CHAT_SEND_MODE_OPTIONS, type ChatSendMode, setChatSendMode, useChatSendMode } from "@/lib/chat-send-mode";
import type { Settings } from "@/lib/types";

import { BasicAuthCard } from "./_components/basic-auth-card";
import { UpdateCard } from "./_components/update-card";

export default function SystemSettingsPage() {
  const { t: uiText } = useI18n();
  const [trafficCapture, setTrafficCapture] = React.useState(false);
  const [agentTrafficBinding, setAgentTrafficBinding] = React.useState(false);
  const [webSearch, setWebSearch] = React.useState(false);
  const [backend, setBackend] = React.useState("ddgs");
  const [braveKeySet, setBraveKeySet] = React.useState(false);
  const [braveKeyInput, setBraveKeyInput] = React.useState("");
  const [tavilyKeySet, setTavilyKeySet] = React.useState(false);
  const [tavilyKeyInput, setTavilyKeyInput] = React.useState("");
  const [savingTavilyKey, setSavingTavilyKey] = React.useState(false);
  const [proxyInput, setProxyInput] = React.useState("");
  const [savingProxy, setSavingProxy] = React.useState(false);
  const [globalProxyInput, setGlobalProxyInput] = React.useState("");
  const [savingGlobalProxy, setSavingGlobalProxy] = React.useState(false);
  const [testing, setTesting] = React.useState(false);
  const [loaded, setLoaded] = React.useState(false);
  const [saving, setSaving] = React.useState(false);
  const [savingKey, setSavingKey] = React.useState(false);
  const [pyInterp, setPyInterp] = React.useState("");
  const [workers, setWorkers] = React.useState("3");
  const [savingWorkers, setSavingWorkers] = React.useState(false);
  // 操作约束注入范围(默认都开)。
  const [injectPlanner, setInjectPlanner] = React.useState(true);
  const [injectWorker, setInjectWorker] = React.useState(true);
  // 实验功能:noa 上下文压缩(默认关)。
  const [noaCompaction, setNoaCompaction] = React.useState(false);
  // 纯前端偏好：不走 /api/settings，直接读写 localStorage。
  const sendMode = useChatSendMode();

  const apply = React.useCallback((s: Settings) => {
    setTrafficCapture(!!s.traffic_capture);
    setAgentTrafficBinding(!!s.agent_traffic_binding);
    setWebSearch(!!s.web_search_enabled);
    setBackend(s.web_search_backend || "ddgs");
    setBraveKeySet(!!s.brave_key_set);
    setTavilyKeySet(!!s.tavily_key_set);
    setProxyInput(s.web_search_proxy ?? "");
    setGlobalProxyInput(s.global_proxy ?? "");
    setPyInterp(s.python_interpreter ?? "");
    setWorkers(String(s.workers ?? 3));
    setInjectPlanner(s.constraints_inject_planner !== false);
    setInjectWorker(s.constraints_inject_worker !== false);
    setNoaCompaction(!!s.noa_compaction);
  }, []);

  const saveWorkers = () => {
    const n = Number(workers);
    if (!Number.isInteger(n) || n <= 0) {
      toast.error(uiText("并发数必须是大于 0 的整数"));
      return;
    }
    setSavingWorkers(true);
    api
      .setSettings({ workers: n })
      .then((s) => {
        apply(s);
        toast.success(uiText("已保存工作并发，运行中任务的常规工作立即生效"));
      })
      .catch((e) => toast.error(uiText("保存失败：") + (e as Error).message))
      .finally(() => setSavingWorkers(false));
  };

  const savePython = () => {
    setSaving(true);
    api
      .setSettings({ python_interpreter: pyInterp.trim() })
      .then((s) => {
        apply(s);
        toast.success(uiText("已保存 Python 解释器配置"));
      })
      .catch((e) => toast.error(uiText("保存失败：") + (e as Error).message))
      .finally(() => setSaving(false));
  };
  const detectPython = () => {
    setSaving(true);
    api
      .detectPython()
      .then((r) => setPyInterp(r.python_interpreter))
      .catch(() => undefined)
      .finally(() => setSaving(false));
  };

  React.useEffect(() => {
    api
      .settings()
      .then(apply)
      .catch(() => undefined)
      .finally(() => setLoaded(true));
  }, [apply]);

  const toggleTraffic = (v: boolean) => {
    setTrafficCapture(v); // optimistic
    setSaving(true);
    api
      .setSettings({ traffic_capture: v })
      .then(apply)
      .catch(() => setTrafficCapture(!v)) // revert on failure
      .finally(() => setSaving(false));
  };

  const toggleInjectPlanner = (v: boolean) => {
    setInjectPlanner(v); // optimistic
    api
      .setSettings({ constraints_inject_planner: v })
      .then(apply)
      .catch(() => setInjectPlanner(!v)); // revert on failure
  };

  const toggleAgentTrafficBinding = (v: boolean) => {
    setAgentTrafficBinding(v);
    setSaving(true);
    api
      .setSettings({ agent_traffic_binding: v })
      .then((s) => {
        apply(s);
        toast.success(v ? uiText("已开启 Agent 自动绑定流量") : uiText("已关闭 Agent 自动绑定流量"));
      })
      .catch((e) => {
        setAgentTrafficBinding(!v);
        toast.error(uiText("保存失败：{v0}", { v0: (e as Error).message }));
      })
      .finally(() => setSaving(false));
  };

  const toggleInjectWorker = (v: boolean) => {
    setInjectWorker(v); // optimistic
    api
      .setSettings({ constraints_inject_worker: v })
      .then(apply)
      .catch(() => setInjectWorker(!v)); // revert on failure
  };

  const toggleNoaCompaction = (v: boolean) => {
    setNoaCompaction(v); // optimistic
    api
      .setSettings({ noa_compaction: v })
      .then((s) => {
        apply(s);
        toast.success(
          v ? uiText("已开启 noa 上下文压缩（对之后启动的运行生效）") : uiText("已关闭 noa 上下文压缩（恢复内置压缩）"),
        );
      })
      .catch((e) => {
        setNoaCompaction(!v); // revert on failure
        toast.error(uiText("保存失败：{v0}", { v0: (e as Error).message }));
      });
  };

  // Persist a web-search patch (enable and/or backend). Optimistic with refetch.
  const saveWebSearch = (patch: Partial<Settings>) => {
    setSaving(true);
    api
      .setSettings(patch)
      .then((s) => {
        apply(s);
        toast.success(uiText("已保存网络搜索配置"));
      })
      .catch((e) => {
        toast.error(uiText("保存失败：") + (e as Error).message);
        api
          .settings()
          .then(apply)
          .catch(() => undefined);
      })
      .finally(() => setSaving(false));
  };

  const saveBraveKey = () => {
    setSavingKey(true);
    api
      .setSettings({ brave_search_api_key: braveKeyInput })
      .then((s) => {
        apply(s);
        setBraveKeyInput("");
        toast.success(uiText("已保存 Brave API Key"));
      })
      .catch((e) => toast.error(uiText("保存失败：") + (e as Error).message))
      .finally(() => setSavingKey(false));
  };

  const saveTavilyKey = () => {
    setSavingTavilyKey(true);
    api
      .setSettings({ tavily_search_api_key: tavilyKeyInput })
      .then((s) => {
        apply(s);
        setTavilyKeyInput("");
        toast.success(uiText("已保存 Tavily API Key"));
      })
      .catch((e) => toast.error(uiText("保存失败：") + (e as Error).message))
      .finally(() => setSavingTavilyKey(false));
  };

  const saveProxy = () => {
    setSavingProxy(true);
    api
      .setSettings({ web_search_proxy: proxyInput.trim() })
      .then((s) => {
        apply(s);
        toast.success(proxyInput.trim() ? uiText("已保存出口代理") : uiText("已清除出口代理（改为直连）"));
      })
      .catch((e) => toast.error(uiText("保存失败：") + (e as Error).message))
      .finally(() => setSavingProxy(false));
  };

  const saveGlobalProxy = () => {
    setSavingGlobalProxy(true);
    api
      .setSettings({ global_proxy: globalProxyInput.trim() })
      .then((s) => {
        apply(s);
        toast.success(globalProxyInput.trim() ? uiText("已保存全局代理") : uiText("已清除全局代理（改为直连）"));
      })
      .catch((e) => toast.error(uiText("保存失败：") + (e as Error).message))
      .finally(() => setSavingGlobalProxy(false));
  };

  // Run a real "test" search ("test") against the CURRENT form values (backend +
  // proxy + entered key), falling back to saved values server-side. Toasts result.
  const runTest = () => {
    setTesting(true);
    api
      .testWebSearch({
        web_search_backend: backend,
        web_search_proxy: proxyInput.trim(),
        brave_search_api_key: braveKeyInput,
        tavily_search_api_key: tavilyKeyInput,
      })
      .then((r) => {
        if (r.ok) toast.success(uiText("搜索测试成功 · {v0} 返回 {v1} 条结果", { v0: r.backend, v1: r.count }));
        else toast.error(uiText("搜索测试失败：") + (r.error || uiText("未知错误")));
      })
      .catch((e) => toast.error(uiText("搜索测试失败：") + (e as Error).message))
      .finally(() => setTesting(false));
  };

  // brave-free selected but no key stored and none being entered → tool stays off.
  const braveNeedsKey = webSearch && backend === "brave-free" && !braveKeySet;

  return (
    <div className="flex flex-1 flex-col gap-4 md:gap-6">
      <div>
        <h1 className="text-xl font-semibold tracking-tight">{uiText("系统配置")}</h1>
        <p className="text-muted-foreground text-sm">{uiText("全局运行时开关")}</p>
      </div>

      {/* 多列而非 grid：网络搜索卡片比其余高数倍，且高度随所选后端变化（brave/tavily
          的 key 输入是条件渲染）。grid 会按最高的一张撑满整行、在旁边留下大片空白，
          多列则自动按内容高度平衡填充。卡片间距靠 mb 而非 gap——多列布局下
          column-gap 只管列间距，行间距要由子元素自己给。 */}
      <div className="columns-1 gap-4 md:gap-6 lg:columns-2">
        <UpdateCard />
        <BasicAuthCard />

        <Card className="mb-4 break-inside-avoid md:mb-6">
          <CardHeader>
            <CardTitle className="flex items-center gap-2 text-base">
              <RadioTowerIcon className="size-4" />
              {uiText("流量捕获")}
            </CardTitle>
            <CardDescription>
              {uiText(
                "开启后，所有 Agent 的 HTTP 流量经记录代理全量落库，并向 Agent 注入 traffic_search / traffic_get\n              工具与代理配置（提示词含代理说明）。",
              )}
              <br />
              {uiText("关闭（默认）时不记录任何流量：Agent")}
              <b>{uiText("不会")}</b>
              {uiText("拿到代理配置与流量工具，提示词也")}
              <b>{uiText("不含")}</b>
              {uiText("代理相关内容。切换后会即时重建 Agent 生效。")}
            </CardDescription>
          </CardHeader>
          <CardContent className="flex items-center justify-between gap-4">
            <Label htmlFor="traffic-capture" className="text-sm font-normal text-muted-foreground">
              {trafficCapture ? uiText("已开启 · 正在记录流量并注入代理") : uiText("已关闭 · 不记录、不注入代理")}
            </Label>
            <Switch
              id="traffic-capture"
              checked={trafficCapture}
              disabled={!loaded || saving}
              onCheckedChange={toggleTraffic}
            />
          </CardContent>
        </Card>

        <Card className="mb-4 break-inside-avoid md:mb-6">
          <CardHeader>
            <CardTitle className="flex items-center gap-2 text-base">
              <RadioTowerIcon className="size-4" />
              {uiText("Agent 自动绑定流量")}
            </CardTitle>
            <CardDescription id="agent-traffic-binding-description">
              {uiText(
                "默认关闭。开启后，漏洞入库时触发的报告 Agent 会核对已有 HTTP 请求/响应，关联对应流量后再编写报告。",
              )}
              <b>{uiText("查阅数据包及额外的工具调用会增加 Token 消耗。")}</b>
              <br />
              {uiText(
                "TCP、未抓包或没有匹配流量时仍可正常上报。此开关不影响流量捕获、人工绑定及已保存证据的查看。 对下一轮 Agent\n              生效；关闭后会立即拒绝新的自动绑定。",
              )}
            </CardDescription>
          </CardHeader>
          <CardContent className="flex items-center justify-between gap-4">
            <Label htmlFor="agent-traffic-binding" className="text-sm font-normal text-muted-foreground">
              {agentTrafficBinding ? uiText("已开启 · 会增加 Token 消耗") : uiText("已关闭 · 可继续人工绑定")}
            </Label>
            <Switch
              id="agent-traffic-binding"
              aria-describedby="agent-traffic-binding-description"
              checked={agentTrafficBinding}
              disabled={!loaded || saving}
              onCheckedChange={toggleAgentTrafficBinding}
            />
          </CardContent>
        </Card>

        <Card className="mb-4 break-inside-avoid md:mb-6">
          <CardHeader>
            <CardTitle className="flex items-center gap-2 text-base">
              <RadioTowerIcon className="size-4" />
              {uiText("全局代理")}
            </CardTitle>
            <CardDescription>
              {uiText("所有 Agent 的")}
              <b>{uiText("目标流量")}</b>
              {uiText("经此代理出网（隐藏源 IP / 走跳板）。支持")} <b>http / https / socks5</b>
              {uiText("，可带")} <code>user:pass</code> {uiText("认证。留空=直连。")}
              <br />
              {uiText("开启")}
              <b>{uiText("流量捕获")}</b>
              {uiText("时，它作为记录代理的")}
              <b>{uiText("上游")}</b>
              {uiText(
                "（流量仍全量落库，再经此代理出网）；关闭捕获时，直接注入\n              Agent 的 bash / WebFetch 出网。与网络搜索代理、LLM 代理相互独立。",
              )}
              <br />
              <b>{uiText("提示")}</b>
              {uiText("：socks5 在")}
              <b>{uiText("关闭捕获")}</b>
              {uiText("时依赖各命令行工具对")} <code>ALL_PROXY</code>{" "}
              {uiText(
                "的支持（curl\n              可用，部分工具可能忽略）； 若主要用 socks5，建议开启流量捕获——此路径由 MITM\n              亲自拨号，工具无感知、稳定生效。",
              )}
            </CardDescription>
          </CardHeader>
          <CardContent className="flex flex-col gap-2">
            <Label htmlFor="global-proxy" className="text-sm font-normal text-muted-foreground">
              {uiText("代理地址")}
            </Label>
            <div className="flex items-center gap-2">
              <Input
                id="global-proxy"
                autoComplete="off"
                placeholder={uiText("socks5://user:pass@host:1080 或 http://host:port（留空=直连）")}
                value={globalProxyInput}
                disabled={!loaded || savingGlobalProxy}
                onChange={(e) => setGlobalProxyInput(e.target.value)}
              />
              <Button type="button" onClick={saveGlobalProxy} disabled={!loaded || savingGlobalProxy}>
                {uiText("保存")}
              </Button>
            </div>
            <p className="text-muted-foreground text-xs">
              {globalProxyInput.trim()
                ? uiText("已配置 · 所有目标流量经此代理出网")
                : uiText("未配置 · 目标流量直连出网")}
            </p>
          </CardContent>
        </Card>

        <Card className="mb-4 break-inside-avoid md:mb-6">
          <CardHeader>
            <CardTitle className="flex items-center gap-2 text-base">
              <ShieldAlertIcon className="size-4" />
              {uiText("操作约束注入")}
            </CardTitle>
            <CardDescription>
              {uiText("开启后，把每个任务的")}
              <b>{uiText("操作约束")}</b>
              {uiText(
                "（在任务总览「操作约束」里维护的 allow/deny 条目）拼进对应 Agent\n              的系统提示，用来框定探索边界（如「仅测当前端口」「禁止爆破」）。",
              )}
              <br />
              {uiText("可分别控制注入到")} <b>{uiText("规划者（planner）")}</b>
              {uiText("与")} <b>{uiText("执行者（worker）")}</b>
              {uiText("；默认都开。切换即时生效（下一轮读取），无需重建 Agent。关闭后该 Agent 不再看到约束。")}
            </CardDescription>
          </CardHeader>
          <CardContent className="flex flex-col gap-4">
            <div className="flex items-center justify-between gap-4">
              <Label htmlFor="inject-planner" className="text-sm font-normal text-muted-foreground">
                {uiText("注入规划者（planner）")}
                {injectPlanner ? uiText(" · 已开启") : uiText(" · 已关闭")}
              </Label>
              <Switch
                id="inject-planner"
                checked={injectPlanner}
                disabled={!loaded}
                onCheckedChange={toggleInjectPlanner}
              />
            </div>
            <div className="flex items-center justify-between gap-4">
              <Label htmlFor="inject-worker" className="text-sm font-normal text-muted-foreground">
                {uiText("注入执行者（worker）")}
                {injectWorker ? uiText(" · 已开启") : uiText(" · 已关闭")}
              </Label>
              <Switch
                id="inject-worker"
                checked={injectWorker}
                disabled={!loaded}
                onCheckedChange={toggleInjectWorker}
              />
            </div>
          </CardContent>
        </Card>

        <Card className="mb-4 break-inside-avoid md:mb-6">
          <CardHeader>
            <CardTitle className="flex items-center gap-2 text-base">
              <FlaskConicalIcon className="size-4" />
              {uiText("实验功能")}
            </CardTitle>
            <CardDescription>
              {uiText("尚在验证中的机制，默认关闭。可能改变 Agent 行为或影响稳定性，请在了解影响后启用。")}
              <br />
              <b>{uiText("noa 上下文压缩")}</b>
              {uiText("：由模型主动压缩长对话历史（norma v0.4.0）。开启后平台接入的四类 Agent（")}
              <b>{uiText("规划者 / 执行者 / 主 Agent / 对话")}</b>
              {uiText(
                "）改用 noa 接管上下文，取代内置压缩，\n              压缩原文会归档到任务工作目录下便于回溯。切换即时生效（对之后启动的运行生效），无需重建 Agent；\n              关闭后立即恢复内置压缩。",
              )}
            </CardDescription>
          </CardHeader>
          <CardContent className="flex items-center justify-between gap-4">
            <Label htmlFor="noa-compaction" className="text-sm font-normal text-muted-foreground">
              {uiText("noa 上下文压缩")}
              {noaCompaction ? uiText(" · 已开启") : uiText(" · 已关闭")}
            </Label>
            <Switch
              id="noa-compaction"
              checked={noaCompaction}
              disabled={!loaded}
              onCheckedChange={toggleNoaCompaction}
            />
          </CardContent>
        </Card>

        <Card className="mb-4 break-inside-avoid md:mb-6">
          <CardHeader>
            <CardTitle className="flex items-center gap-2 text-base">
              <SearchIcon className="size-4" />
              {uiText("网络搜索")}
            </CardTitle>
            <CardDescription>
              {uiText("这是网络搜索的")}
              <b>{uiText("总开关 + 来源配置")}</b>
              {uiText("。开启后，才能在")}
              <b>{uiText("每个 Agent 的配置")}</b>
              {uiText("里单独选择是否启用")}
              <b>web_search</b>
              {uiText("（仅返回标题/链接/摘要，不抓取正文；抓取由 WebFetch 负责）。网络搜索")}
              <b>{uiText("不走")}</b>
              {uiText("记录代理，独立于流量捕获。")}
              <br />
              {uiText("来源可选")} <b>DuckDuckGo（ddgs）</b>
              {uiText("（无需 Key）、")}
              <b>{uiText("Brave（免费版）")}</b>
              {uiText("（需填写 Brave API Key）、")} <b>Tavily</b>
              {uiText("（需填写 Tavily API Key）或")} <b>DeepSeek</b>
              {uiText("（复用当前 LLM 配置）。总开关关闭时，各\n              Agent 的网络搜索开关不可用。")}
            </CardDescription>
          </CardHeader>
          <CardContent className="flex flex-col gap-4">
            <div className="flex items-center justify-between gap-4">
              <Label htmlFor="web-search" className="text-sm font-normal text-muted-foreground">
                {webSearch
                  ? uiText("总开关已开启 · 可在各 Agent 配置里单独启用")
                  : uiText("已关闭 · 各 Agent 无法启用网络搜索")}
              </Label>
              <Switch
                id="web-search"
                checked={webSearch}
                disabled={!loaded || saving}
                onCheckedChange={(v) => {
                  setWebSearch(v); // optimistic
                  saveWebSearch({ web_search_enabled: v });
                }}
              />
            </div>

            {webSearch && (
              <div className="flex items-center justify-between gap-4">
                <Label htmlFor="web-search-backend" className="text-sm font-normal text-muted-foreground">
                  {uiText("搜索来源")}
                </Label>
                <Select
                  value={backend}
                  disabled={!loaded || saving}
                  onValueChange={(v) => {
                    setBackend(v); // optimistic
                    saveWebSearch({ web_search_backend: v });
                  }}
                >
                  <SelectTrigger id="web-search-backend" aria-label={uiText("搜索来源")} className="w-48 shrink-0">
                    <SelectValue placeholder={uiText("选择来源")} />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="ddgs">{uiText("DuckDuckGo（ddgs · 免费无 Key）")}</SelectItem>
                    <SelectItem value="brave-free">{uiText("Brave（免费版 · 需 Key）")}</SelectItem>
                    <SelectItem value="tavily">{uiText("Tavily（需 Key）")}</SelectItem>
                    <SelectItem value="deepseek">{uiText("DeepSeek（官方）")}</SelectItem>
                  </SelectContent>
                </Select>
              </div>
            )}

            {webSearch && backend === "deepseek" && (
              <div className="border-border/60 bg-muted/30 flex flex-col gap-2 rounded-md border p-3">
                <p className="text-sm font-medium">{uiText("DeepSeek 官方联网搜索")}</p>
                <p className="text-muted-foreground text-xs leading-relaxed">
                  {uiText("该来源直接复用")}
                  <b>{uiText("当前激活的 LLM 配置")}</b>
                  {uiText("。因此它")}
                  <b>{uiText("仅支持 DeepSeek 官方模型")}</b>
                  {uiText("，且该配置")}
                  <b>{uiText("必须使用 anthropic 协议")}</b>
                  {uiText("——DeepSeek 的 OpenAI 协议端点不支持服务端搜索。切换 LLM 配置后此来源可能失效。")}
                </p>
                <p className="text-muted-foreground text-xs leading-relaxed">
                  {uiText("与其它来源不同，搜索由")} <b>{uiText("DeepSeek 服务端执行")}</b>
                  {uiText("：每次搜索会额外消耗一次模型调用（产生 Token\n                  费用），搜索请求")}
                  <b>{uiText("不经过上面的出口代理")}</b>
                  {uiText("，也")}
                  <b>{uiText("不计入流量留痕")}</b>
                  {uiText("；返回结果")}
                  <b>{uiText("只有标题和链接")}</b>
                  {uiText("（无摘要），需要正文时由 WebFetch 抓取。")}
                </p>
                <p className="text-muted-foreground text-xs leading-relaxed">
                  {uiText("是否满足上述条件由你自行确认，系统不做拦截；可用下方「测试搜索」按钮实际跑一次来验证。")}
                </p>
              </div>
            )}

            {webSearch && backend === "brave-free" && (
              <div className="flex flex-col gap-2">
                <Label htmlFor="brave-key" className="text-sm font-normal text-muted-foreground">
                  Brave Search API Key
                  {braveKeySet && <span className="ml-2 text-xs text-emerald-500">{uiText("已配置")}</span>}
                </Label>
                <div className="flex items-center gap-2">
                  <Input
                    id="brave-key"
                    type="password"
                    autoComplete="off"
                    placeholder={braveKeySet ? uiText("已配置（留空则不变）") : uiText("输入 Brave API Key")}
                    value={braveKeyInput}
                    disabled={!loaded || savingKey}
                    onChange={(e) => setBraveKeyInput(e.target.value)}
                  />
                  <Button
                    type="button"
                    onClick={saveBraveKey}
                    disabled={!loaded || savingKey || braveKeyInput.trim() === ""}
                  >
                    {uiText("保存")}
                  </Button>
                </div>
                {braveNeedsKey && (
                  <p className="text-xs text-amber-500">
                    {uiText("已选择 Brave 但尚未配置 Key —— 在保存 Key 之前，搜索工具不会启用。")}
                  </p>
                )}
                <p className="text-muted-foreground text-xs">
                  {uiText("免费版额度约 2,000 次/月。前往 https://brave.com/search/api/ 获取 Key。")}
                </p>
              </div>
            )}

            {webSearch && backend === "tavily" && (
              <div className="flex flex-col gap-2">
                <Label htmlFor="tavily-key" className="text-sm font-normal text-muted-foreground">
                  Tavily Search API Key
                  {tavilyKeySet && <span className="ml-2 text-xs text-emerald-500">{uiText("已配置")}</span>}
                </Label>
                <div className="flex items-center gap-2">
                  <Input
                    id="tavily-key"
                    type="password"
                    autoComplete="off"
                    placeholder={
                      tavilyKeySet ? uiText("已配置（留空则不变）") : uiText("输入 Tavily API Key（tvly-…）")
                    }
                    value={tavilyKeyInput}
                    disabled={!loaded || savingTavilyKey}
                    onChange={(e) => setTavilyKeyInput(e.target.value)}
                  />
                  <Button
                    type="button"
                    onClick={saveTavilyKey}
                    disabled={!loaded || savingTavilyKey || tavilyKeyInput.trim() === ""}
                  >
                    {uiText("保存")}
                  </Button>
                </div>
                {webSearch && backend === "tavily" && !tavilyKeySet && (
                  <p className="text-xs text-amber-500">
                    {uiText("已选择 Tavily 但尚未配置 Key —— 在保存 Key 之前，搜索工具不会启用。")}
                  </p>
                )}
                <p className="text-muted-foreground text-xs">
                  {uiText("前往 https://tavily.com 注册并获取 API Key。")}
                </p>
              </div>
            )}

            {webSearch && (
              <div className="flex flex-col gap-2">
                <Label htmlFor="ws-proxy" className="text-sm font-normal text-muted-foreground">
                  {uiText("出口代理（可选）")}
                </Label>
                <div className="flex items-center gap-2">
                  <Input
                    id="ws-proxy"
                    autoComplete="off"
                    placeholder={uiText("http://host:port 或 socks5://host:port（留空=直连）")}
                    value={proxyInput}
                    disabled={!loaded || savingProxy}
                    onChange={(e) => setProxyInput(e.target.value)}
                  />
                  <Button type="button" onClick={saveProxy} disabled={!loaded || savingProxy}>
                    {uiText("保存")}
                  </Button>
                </div>
                <p className="text-muted-foreground text-xs">
                  {uiText(
                    "独立出口代理，仅用于访问搜索端点（VPN/SOCKS 等）。与记录流量的 MITM 代理无关；网络不通时经此代理访问。",
                  )}
                </p>
              </div>
            )}

            {webSearch && (
              <div className="flex items-center justify-between gap-4 border-t pt-4">
                <p className="text-muted-foreground text-xs">
                  {uiText("用当前配置（来源 + 代理 + Key）实际搜索一次「test」，验证是否可用。")}
                </p>
                <Button
                  type="button"
                  variant="outline"
                  onClick={runTest}
                  disabled={!loaded || testing}
                  className="shrink-0"
                >
                  {testing ? uiText("测试中…") : uiText("测试搜索")}
                </Button>
              </div>
            )}
          </CardContent>
        </Card>

        <Card className="mb-4 break-inside-avoid md:mb-6">
          <CardHeader>
            <CardTitle className="flex items-center gap-2 text-base">
              <RadioTowerIcon className="size-4" />
              {uiText("自定义脚本 · Python 解释器")}
            </CardTitle>
            <CardDescription>
              {uiText("自定义")} <b>script</b>{" "}
              {uiText(
                "类型工具用它跑 Python。开机会自动检测（python3 优先）；此处可手填 venv /\n              特定版本的绝对路径，留空则运行时自动检测。",
              )}
            </CardDescription>
          </CardHeader>
          <CardContent className="flex flex-col gap-3">
            <div className="flex items-center gap-2">
              <Input
                className="font-mono text-sm"
                placeholder={uiText("/usr/bin/python3（留空=自动检测）")}
                value={pyInterp}
                disabled={!loaded || saving}
                onChange={(e) => setPyInterp(e.target.value)}
              />
              <Button variant="outline" onClick={detectPython} disabled={!loaded || saving}>
                {uiText("重新检测")}
              </Button>
              <Button onClick={savePython} disabled={!loaded || saving}>
                {uiText("保存")}
              </Button>
            </div>
          </CardContent>
        </Card>

        <Card className="mb-4 break-inside-avoid md:mb-6">
          <CardHeader>
            <CardTitle className="flex items-center gap-2 text-base">
              <CpuIcon className="size-4" />
              {uiText("工作并发 · Work Agent 数")}
            </CardTitle>
            <CardDescription>
              {uiText("每个任务中常规工作 agent 的并发上限（默认 3），独立于同时运行的任务数上限。")}
              <b>{uiText("保存后立即应用于运行中的任务。")}</b>
              {uiText("增大可增加并行工作；缩小让当前工作自然完成，新工作按新上限开始。并发越高，资源消耗越大。")}
            </CardDescription>
          </CardHeader>
          <CardContent className="flex flex-col gap-3">
            <div className="flex items-center gap-2">
              <Input
                type="number"
                min={1}
                className="w-32 font-mono text-sm"
                placeholder="3"
                value={workers}
                disabled={!loaded || savingWorkers}
                onChange={(e) => setWorkers(e.target.value)}
              />
              <Button onClick={saveWorkers} disabled={!loaded || savingWorkers}>
                {uiText("保存")}
              </Button>
            </div>
          </CardContent>
        </Card>

        <Card className="mb-4 break-inside-avoid md:mb-6">
          <CardHeader>
            <CardTitle className="flex items-center gap-2 text-base">
              <KeyboardIcon className="size-4" />
              {uiText("会话输入框发送键位")}
            </CardTitle>
            <CardDescription>
              {uiText("对话页与任务详情的主 Agent 会话输入框共用此设置，选择后立即生效、无需保存。")}
              <br />
              {uiText("该偏好")}
              <b>{uiText("只存在本浏览器")}</b>
              {uiText("，不随账号同步，换浏览器或清理站点数据后需重新设置。")}
            </CardDescription>
          </CardHeader>
          <CardContent className="flex items-center justify-between gap-4">
            <Label htmlFor="chat-send-mode" className="text-sm font-normal text-muted-foreground">
              {uiText("发送方式")}
            </Label>
            <Select value={sendMode} onValueChange={(v) => setChatSendMode(v as ChatSendMode)}>
              <SelectTrigger id="chat-send-mode" aria-label={uiText("发送方式")} className="w-72">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {CHAT_SEND_MODE_OPTIONS.map((option) => (
                  <SelectItem key={option.value} value={option.value}>
                    {option.label}
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          </CardContent>
        </Card>
      </div>
    </div>
  );
}
