import { Card } from "@/components/ui/card";
import { TableBody, TableCell, TableHead, TableHeader, TableRow } from "@/components/ui/table";

/** 图表对应的数据表，表头在滚动时固定。 */
export function DataTable({ head, rows }: { head: string[]; rows: string[][] }) {
  return (
    <Card className="max-h-[65vh] overflow-auto py-0" tabIndex={0} role="region" aria-label="数据表">
      <table className="w-full text-sm tabular-nums">
        <TableHeader>
          <TableRow>
            {head.map((h, i) => (
              <TableHead key={i} className={`sticky top-0 bg-card px-4 text-muted-foreground shadow-[inset_0_-1px_0_var(--border)] ${i ? "text-right" : ""}`}>{h}</TableHead>
            ))}
          </TableRow>
        </TableHeader>
        <TableBody>
          {rows.map((row) => (
            <TableRow key={row[0]}>
              {row.map((v, i) => <TableCell key={i} className={`px-4 ${i ? "text-right" : ""}`}>{v}</TableCell>)}
            </TableRow>
          ))}
        </TableBody>
      </table>
    </Card>
  );
}
