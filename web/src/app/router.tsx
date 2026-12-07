import { lazy, Suspense } from "react";
import { createBrowserRouter, Navigate, useParams, useRouteError } from "react-router-dom";
import { AppShell } from "./AppShell";
import { GatewayGate } from "./GatewayGate";
import { PageError, Skeleton } from "../components/ui/feedback";

const OverviewPage = lazy(() => import("../features/overview/OverviewPage"));
const RequestsPage = lazy(() => import("../features/requests/RequestsPage"));
const RequestDetailPage = lazy(() => import("../features/requests/RequestDetailPage"));
const ChannelsPage = lazy(() => import("../features/channels/ChannelsPage"));
const ChannelDetailPage = lazy(() => import("../features/channels/ChannelDetailPage"));
const ChannelFormPage = lazy(() => import("../features/channels/ChannelFormPage"));
const ModelsPage = lazy(() => import("../features/supply/ModelsPage"));
const ProxiesPage = lazy(() => import("../features/supply/ProxiesPage"));
const RoutesPage = lazy(() => import("../features/routes/RoutesPage"));
const RouteEditorPage = lazy(() => import("../features/routes/RouteEditorPage"));
const PlaygroundPage = lazy(() => import("../features/playground/PlaygroundPage"));
const GenerationsPage = lazy(() => import("../features/generations/GenerationsPage"));
const GenerationDetailPage = lazy(() => import("../features/generations/GenerationDetailPage"));
const CostPage = lazy(() => import("../features/cost/CostPage"));
const PricesPage = lazy(() => import("../features/cost/PricesPage"));
const ProjectsPage = lazy(() => import("../features/quotas/ProjectsPage"));
const ProjectDetailPage = lazy(() => import("../features/quotas/ProjectDetailPage"));
const ApiKeysPage = lazy(() => import("../features/access/ApiKeysPage"));
const AdminTokensPage = lazy(() => import("../features/access/AdminTokensPage"));
const CachePage = lazy(() => import("../features/system/CachePage"));
const TracingPage = lazy(() => import("../features/system/TracingPage"));
const PluginsPage = lazy(() => import("../features/system/PluginsPage"));
const PluginEditorPage = lazy(() => import("../features/system/PluginEditorPage"));
const ResiliencePage = lazy(() => import("../features/system/ResiliencePage"));
const ActionsPage = lazy(() => import("../features/system/ActionsPage"));
const GettingStartedPage = lazy(() => import("../features/getting-started/GettingStartedPage"));
const HelpPage = lazy(() => import("../features/HelpPage"));
const NotFoundPage = lazy(() => import("../features/NotFoundPage"));

function LegacyPluginRedirect() {
  const { pluginId = "" } = useParams();
  return <Navigate to={`/plugins/${pluginId}`} replace />;
}

function RouteFallback() {
  return (
    <div className="space-y-4" aria-busy="true" aria-label="正在加载页面">
      <Skeleton className="h-8 w-64" />
      <Skeleton className="h-4 w-96" />
      <div className="grid gap-4 sm:grid-cols-2 xl:grid-cols-4">
        {Array.from({ length: 4 }, (_, index) => (
          <Skeleton key={index} className="h-24" />
        ))}
      </div>
      <Skeleton className="h-72" />
    </div>
  );
}

function page(node: React.ReactNode) {
  return <Suspense fallback={<RouteFallback />}>{node}</Suspense>;
}

function RouteError() {
  const error = useRouteError();
  const message =
    error instanceof Error ? error.message : "页面加载失败，请刷新后重试";
  return (
    <div className="mx-auto max-w-2xl px-4 py-16">
      <PageError title="页面无法显示" message={message} onRetry={() => window.location.reload()} />
    </div>
  );
}

export const router = createBrowserRouter([
  {
    path: "/",
    element: (
      <GatewayGate>
        <AppShell />
      </GatewayGate>
    ),
    errorElement: <RouteError />,
    children: [
      { index: true, element: <Navigate to="/overview" replace /> },
      // 工作台
      { path: "overview", element: page(<OverviewPage />) },
      { path: "playground", element: page(<PlaygroundPage />) },
      { path: "generations", element: page(<GenerationsPage />) },
      { path: "generations/:taskId", element: page(<GenerationDetailPage />) },

      // 模型与渠道
      { path: "channels", element: page(<ChannelsPage />) },
      { path: "channels/:channelId", element: page(<ChannelDetailPage />) },
      { path: "channels/:channelId/edit", element: page(<ChannelFormPage />) },
      { path: "models", element: page(<ModelsPage />) },
      { path: "proxies", element: page(<ProxiesPage />) },
      { path: "plugins", element: page(<PluginsPage />) },
      { path: "plugins/:pluginId", element: page(<PluginEditorPage />) },

      // 路由与策略
      { path: "routes", element: page(<RoutesPage />) },
      { path: "routes/:routeId", element: page(<RouteEditorPage />) },
      { path: "resilience", element: page(<ResiliencePage />) },
      { path: "cache", element: page(<CachePage />) },

      // 流量与用量
      { path: "requests", element: page(<RequestsPage />) },
      { path: "requests/:requestId", element: page(<RequestDetailPage />) },
      { path: "cost", element: page(<CostPage />) },
      { path: "cost/prices", element: page(<PricesPage />) },
      { path: "tracing", element: page(<TracingPage />) },

      // 接入与权限
      { path: "access/api-keys", element: page(<ApiKeysPage />) },
      { path: "quotas/projects", element: page(<ProjectsPage />) },
      { path: "quotas/projects/:projectId", element: page(<ProjectDetailPage />) },
      { path: "access/admin-tokens", element: page(<AdminTokensPage />) },
      { path: "access/actions", element: page(<ActionsPage />) },

      // 旧路由兼容重定向
      { path: "system/cache", element: <Navigate to="/cache" replace /> },
      { path: "system/tracing", element: <Navigate to="/tracing" replace /> },
      { path: "system/plugins", element: <Navigate to="/plugins" replace /> },
      { path: "system/plugins/:pluginId", element: <LegacyPluginRedirect /> },
      { path: "system/resilience", element: <Navigate to="/resilience" replace /> },
      { path: "system/actions", element: <Navigate to="/access/actions" replace /> },

      // 辅助页面
      { path: "getting-started", element: page(<GettingStartedPage />) },
      { path: "help", element: page(<HelpPage />) },
      { path: "*", element: page(<NotFoundPage />) },
    ],
  },
]);

/** Paths registered by the console, derived from the live router config. */
export const ROUTE_PATHS = (router.routes[0].children ?? [])
  .map((route) => (route.path ? `/${route.path}` : "/"))
  .filter((path) => path !== "/");
