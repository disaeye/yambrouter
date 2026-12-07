import { Link } from "react-router-dom";
import { Compass } from "lucide-react";
import { EmptyState } from "../components/ui/feedback";

export default function NotFoundPage() {
  return (
    <div className="mx-auto max-w-lg py-16">
      <EmptyState
        title="页面不存在"
        description="地址可能已经改变，或者这个页面还没有创建。"
        action={
          <Link
            to="/overview"
            className="inline-flex h-9 items-center gap-2 rounded-[var(--radius-control)] border border-brand bg-brand px-3 text-[13px] font-medium text-on-brand"
          >
            <Compass className="h-4 w-4" />
            返回总览
          </Link>
        }
      />
    </div>
  );
}
