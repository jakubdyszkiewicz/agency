import { listReviews, listVerifications, type Ticket } from "../shared/board";

type Rpc<I, O> = (input: I) => Promise<O>;
type Ids = { serverUrl: string; ticketId: number };

/** The ticket's transition attempts, shared by the stage panel's Checks and the Trace links. */
export function verificationsQuery(rpc: Rpc<Ids, Awaited<ReturnType<typeof listVerifications.output.parse>>>, serverUrl: string, ticket: Ticket) {
  return { queryKey: ["agency-verifications", serverUrl, ticket.id, ticket.updated_at], queryFn: () => rpc({ serverUrl, ticketId: ticket.id }), refetchInterval: 5000, retry: false, placeholderData: <T,>(previous: T | undefined) => previous };
}

/** The ticket's reviews, shared by the stage panel and the Trace links. */
export function reviewsQuery(rpc: Rpc<Ids, Awaited<ReturnType<typeof listReviews.output.parse>>>, serverUrl: string, ticket: Ticket) {
  const r = ticket.review;
  return {
    queryKey: ["agency-reviews", serverUrl, ticket.id, ticket.updated_at, r?.id, r?.status, r?.round, r?.open_blocking_findings, r?.undecided_suggestions, r?.declined_suggestions],
    queryFn: () => rpc({ serverUrl, ticketId: ticket.id }), refetchInterval: 5000, retry: false, placeholderData: <T,>(previous: T | undefined) => previous,
  };
}

/** The board snapshot. The board and every workspace row badge observe this one query. */
export function boardQuery<Board>(rpc: Rpc<{ serverUrl: string; includeArchived: boolean }, Board>, hostId: string, serverUrl: string, revision: string | number, includeArchived: boolean) {
  return {
    queryKey: ["agency-ui", hostId, serverUrl, revision, includeArchived] as const,
    queryFn: () => rpc({ serverUrl, includeArchived }),
    refetchInterval: 5000, staleTime: 2000, retry: false as const,
  };
}

/** The badges back off while the Agency server cannot be reached; the board shows that error when opened. */
export const badgeRefetchInterval = (status: string) => status === "error" ? 30_000 : 5_000;
