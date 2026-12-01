import { Component, type ErrorInfo, type ReactNode } from "react";
import { RotateCw, TriangleAlert } from "lucide-react";
import { explain } from "@/lib/api";
import { Button, Card, EmptyState } from "@/ui/kit";

/** Shown in place of a page whose first load failed. */
export function LoadError({ error, retry }: { error: unknown; retry: () => void }) {
  return (
    <Card>
      <EmptyState
        icon={<TriangleAlert className="h-5 w-5" />}
        title="Couldn't load this page"
        description={explain(error)}
        action={
          <Button variant="secondary" onClick={retry}>
            <RotateCw className="h-4 w-4" /> Try again
          </Button>
        }
      />
    </Card>
  );
}

/** Catches a crashing page so the rest of the panel stays usable. */
export class ErrorBoundary extends Component<{ children: ReactNode; resetKey?: string }, { error: Error | null }> {
  state = { error: null as Error | null };

  static getDerivedStateFromError(error: Error) {
    return { error };
  }

  componentDidCatch(error: Error, info: ErrorInfo) {
    console.error("page crashed:", error, info.componentStack);
  }

  componentDidUpdate(prev: { resetKey?: string }) {
    if (prev.resetKey !== this.props.resetKey && this.state.error) this.setState({ error: null });
  }

  render() {
    if (!this.state.error) return this.props.children;
    return (
      <Card>
        <EmptyState
          icon={<TriangleAlert className="h-5 w-5" />}
          title="Something went wrong on this page"
          description={this.state.error.message}
          action={
            <Button variant="secondary" onClick={() => this.setState({ error: null })}>
              <RotateCw className="h-4 w-4" /> Reload page
            </Button>
          }
        />
      </Card>
    );
  }
}
