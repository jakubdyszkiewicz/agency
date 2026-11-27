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
