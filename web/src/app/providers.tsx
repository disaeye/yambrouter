import { createContext, useContext, useEffect, useMemo, useState } from "react";
import type { ReactNode } from "react";
import { QueryClientProvider, useQuery } from "@tanstack/react-query";
import { queryClient } from "../lib/query";
import { ToastProvider } from "../components/ui/toast";
import { TooltipProvider } from "../components/ui/menu";
import { ThemeProvider } from "./theme";
import {
  GATEWAY_PROBE_PATH,
  getAdminToken,
  probeGateway,
  setAdminToken,
  setUnauthorizedHandler,
} from "../lib/api";
import type { GatewayProbe } from "../lib/api";

type GatewayStatus = "checking" | "online" | "unauthorized" | "offline";

interface GatewayContextValue {
  status: GatewayStatus;
  probe: GatewayProbe | null;
  origin: string;
  token: string;
  unauthorized: boolean;
  tokenDialogOpen: boolean;
  openTokenDialog: () => void;
  closeTokenDialog: () => void;
  saveToken: (token: string) => void;
  retry: () => void;
}

const GatewayContext = createContext<GatewayContextValue | null>(null);

export function useGateway(): GatewayContextValue {
  const context = useContext(GatewayContext);
  if (!context) throw new Error("useGateway must be used inside AppProviders");
  return context;
}

function GatewayProvider({ children }: { children: ReactNode }) {
  const [token, setToken] = useState(getAdminToken);
  const [unauthorized, setUnauthorized] = useState(false);
  const [tokenDialogOpen, setTokenDialogOpen] = useState(false);

  useEffect(() => {
    setUnauthorizedHandler(() => {
      setUnauthorized(true);
      setTokenDialogOpen(true);
    });
    return () => setUnauthorizedHandler(null);
  }, []);

  const probeQuery = useQuery({
    queryKey: ["gateway-probe"],
    queryFn: () => probeGateway(),
    retry: false,
    refetchInterval: (query) => (query.state.data?.ok ? false : 5000),
    refetchOnWindowFocus: true,
    staleTime: 5000,
  });

  const probe = probeQuery.data ?? null;

  const status: GatewayStatus = probeQuery.isPending
    ? "checking"
    : probe?.ok
      ? unauthorized
        ? "unauthorized"
        : "online"
      : "offline";

  const value = useMemo<GatewayContextValue>(
    () => ({
      status,
      probe,
      origin: window.location.origin,
      token,
      unauthorized,
      tokenDialogOpen,
      openTokenDialog: () => setTokenDialogOpen(true),
      closeTokenDialog: () => setTokenDialogOpen(false),
      saveToken: (next: string) => {
        setAdminToken(next);
        setToken(next);
        setUnauthorized(false);
        setTokenDialogOpen(false);
        queryClient.invalidateQueries();
      },
      retry: () => {
        setUnauthorized(false);
        void probeQuery.refetch();
        void queryClient.invalidateQueries();
      },
    }),
    [probe, probeQuery, status, token, unauthorized, tokenDialogOpen],
  );

  return <GatewayContext.Provider value={value}>{children}</GatewayContext.Provider>;
}

export function AppProviders({ children }: { children: ReactNode }) {
  return (
    <ThemeProvider>
      <QueryClientProvider client={queryClient}>
        <ToastProvider>
          <TooltipProvider>
            <GatewayProvider>{children}</GatewayProvider>
          </TooltipProvider>
        </ToastProvider>
      </QueryClientProvider>
    </ThemeProvider>
  );
}

/** 供页面展示当前探测路径，离线页面会用到。 */
export const PROBE_PATH = GATEWAY_PROBE_PATH;
