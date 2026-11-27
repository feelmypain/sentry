import { ApprovalRecords } from "@/components/approval-records";
import { PageHeader } from "@/components/page-header";

export default function ApprovalsPage() {
  return (
    <div className="flex min-w-0 flex-1 flex-col gap-6">
      <PageHeader title="Approvals" description="Pending tool approvals and historical review decisions." />
      <div className="[&>div>div:first-child>div:first-child>h1]:hidden [&>div>div:first-child>div:first-child>svg]:hidden [&>div>p]:hidden">
        <ApprovalRecords />
      </div>
    </div>
  );
}
