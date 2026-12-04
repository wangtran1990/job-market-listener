import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { ToastProvider } from "./components/Toast";
import { ErrorBoundary } from "./components/ErrorBoundary";
import { Router } from "./router";

const queryClient = new QueryClient();

export function App() {
  return (
    <QueryClientProvider client={queryClient}>
      <ToastProvider>
        <ErrorBoundary fallback={<div>Application error. Please refresh.</div>}>
          <Router />
        </ErrorBoundary>
      </ToastProvider>
    </QueryClientProvider>
  );
}
