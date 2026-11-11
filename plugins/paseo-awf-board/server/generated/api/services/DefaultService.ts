/* generated using openapi-typescript-codegen -- do not edit */
/* istanbul ignore file */
/* tslint:disable */
/* eslint-disable */
import type { Acceptance } from '../models/Acceptance.ts';
import type { AcceptTicket } from '../models/AcceptTicket.ts';
import type { ApplyResult } from '../models/ApplyResult.ts';
import type { ArchiveResult } from '../models/ArchiveResult.ts';
import type { Attachment } from '../models/Attachment.ts';
import type { AttachmentList } from '../models/AttachmentList.ts';
import type { Board } from '../models/Board.ts';
import type { ClaimTicket } from '../models/ClaimTicket.ts';
import type { Config } from '../models/Config.ts';
import type { CreateFinding } from '../models/CreateFinding.ts';
import type { CreateTicket } from '../models/CreateTicket.ts';
import type { DecideFinding } from '../models/DecideFinding.ts';
import type { Dispatch } from '../models/Dispatch.ts';
import type { Error } from '../models/Error.ts';
import type { EscalatePullRequest } from '../models/EscalatePullRequest.ts';
import type { Finding } from '../models/Finding.ts';
import type { LaunchDispatchReceipt } from '../models/LaunchDispatchReceipt.ts';
import type { LaunchDispatchRequest } from '../models/LaunchDispatchRequest.ts';
import type { PullRequest } from '../models/PullRequest.ts';
import type { PullRequestList } from '../models/PullRequestList.ts';
import type { PullRequestSummary } from '../models/PullRequestSummary.ts';
import type { ReplyToFinding } from '../models/ReplyToFinding.ts';
import type { ResumePullRequest } from '../models/ResumePullRequest.ts';
import type { Review } from '../models/Review.ts';
import type { ReviewList } from '../models/ReviewList.ts';
import type { SubmitReview } from '../models/SubmitReview.ts';
import type { Ticket } from '../models/Ticket.ts';
import type { TransitionTicket } from '../models/TransitionTicket.ts';
import type { UpdateDispatch } from '../models/UpdateDispatch.ts';
import type { UpdateFinding } from '../models/UpdateFinding.ts';
import type { VerificationList } from '../models/VerificationList.ts';
import type { CancelablePromise } from '../core/CancelablePromise.ts';
import type { BaseHttpRequest } from '../core/BaseHttpRequest.ts';
export class DefaultService {
    constructor(public readonly httpRequest: BaseHttpRequest) {}
    /**
     * @returns Board Success
     * @returns Error Error
     * @throws ApiError
     */
    public getBoard({
        includeArchived,
    }: {
        /**
         * Include archived tickets in the board snapshot.
         */
        includeArchived?: boolean,
    }): CancelablePromise<Board | Error> {
        return this.httpRequest.request({
            method: 'GET',
            url: '/api/v1/board',
            query: {
                'include_archived': includeArchived,
            },
            errors: {
                400: `Invalid request`,
                401: `Missing, invalid, expired, or revoked access token.`,
                403: `Authenticated principal is not authorized for this operation or resource.`,
                500: `Internal server error`,
            },
        });
    }
    /**
     * @returns Error Error
     * @returns Ticket Success
     * @throws ApiError
     */
    public createTicket({
        requestBody,
    }: {
        requestBody: CreateTicket,
    }): CancelablePromise<Error | Ticket> {
        return this.httpRequest.request({
            method: 'POST',
            url: '/api/v1/tickets',
            body: requestBody,
            mediaType: 'application/json',
            errors: {
                400: `Invalid request`,
                401: `Missing, invalid, expired, or revoked access token.`,
                403: `Authenticated principal is not authorized for this operation or resource.`,
                404: `Resource not found`,
                500: `Internal server error`,
            },
        });
    }
    /**
     * @returns Ticket Success
     * @returns Error Error
     * @throws ApiError
     */
    public getTicket({
        id,
    }: {
        id: string,
    }): CancelablePromise<Ticket | Error> {
        return this.httpRequest.request({
            method: 'GET',
            url: '/api/v1/tickets/{id}',
            path: {
                'id': id,
            },
            errors: {
                400: `Invalid request`,
                401: `Missing, invalid, expired, or revoked access token.`,
                403: `Authenticated principal is not authorized for this operation or resource.`,
                404: `Resource not found`,
                500: `Internal server error`,
            },
        });
    }
    /**
     * @returns Error Error
     * @throws ApiError
     */
    public deleteTicket({
        id,
    }: {
        id: string,
    }): CancelablePromise<Error> {
        return this.httpRequest.request({
            method: 'DELETE',
            url: '/api/v1/tickets/{id}',
            path: {
                'id': id,
            },
            errors: {
                400: `Invalid request`,
                401: `Missing, invalid, expired, or revoked access token.`,
                403: `Authenticated principal is not authorized for this operation or resource.`,
                404: `Resource not found`,
                500: `Internal server error`,
            },
        });
    }
    /**
     * Archives a ticket in any stage. AWF cancels its queued handoffs and wake-ups, then archives the linked Paseo workspace, which stops its agents. Archived tickets keep their history and can be deleted.
     * @returns ArchiveResult Success
     * @returns Error Error
     * @throws ApiError
     */
    public archiveTicket({
        id,
    }: {
        id: string,
    }): CancelablePromise<ArchiveResult | Error> {
        return this.httpRequest.request({
            method: 'POST',
            url: '/api/v1/tickets/{id}/archive',
            path: {
                'id': id,
            },
            errors: {
                400: `Invalid request`,
                401: `Missing, invalid, expired, or revoked access token.`,
                403: `Authenticated principal is not authorized for this operation or resource.`,
                404: `Resource not found`,
                409: `A dispatch, verification or handoff delivery is in progress`,
                500: `Internal server error`,
            },
        });
    }
    /**
     * @returns Acceptance Success
     * @returns Error Error
     * @throws ApiError
     */
    public acceptTicket({
        id,
        requestBody,
    }: {
        id: string,
        requestBody: AcceptTicket,
    }): CancelablePromise<Acceptance | Error> {
        return this.httpRequest.request({
            method: 'POST',
            url: '/api/v1/tickets/{id}/accept',
            path: {
                'id': id,
            },
            body: requestBody,
            mediaType: 'application/json',
            errors: {
                400: `Invalid request`,
                401: `Missing, invalid, expired, or revoked access token.`,
                403: `Authenticated principal is not authorized for this operation or resource.`,
                404: `Resource not found`,
                409: `Operation conflicts with the current state`,
                500: `Internal server error`,
            },
        });
    }
    /**
     * @returns Ticket Success
     * @returns Error Error
     * @throws ApiError
     */
    public claimTicket({
        id,
        requestBody,
    }: {
        id: string,
        requestBody: ClaimTicket,
    }): CancelablePromise<Ticket | Error> {
        return this.httpRequest.request({
            method: 'POST',
            url: '/api/v1/tickets/{id}/claim',
            path: {
                'id': id,
            },
            body: requestBody,
            mediaType: 'application/json',
            errors: {
                400: `Invalid request`,
                401: `Missing, invalid, expired, or revoked access token.`,
                403: `Authenticated principal is not authorized for this operation or resource.`,
                404: `Resource not found`,
                409: `Operation conflicts with the current state`,
                500: `Internal server error`,
            },
        });
    }
    /**
     * @returns LaunchDispatchReceipt Agent launched
     * @returns Error Error
     * @throws ApiError
     */
    public launchDispatch({
        id,
        requestBody,
    }: {
        id: string,
        requestBody: LaunchDispatchRequest,
    }): CancelablePromise<LaunchDispatchReceipt | Error> {
        return this.httpRequest.request({
            method: 'POST',
            url: '/api/v1/tickets/{id}/dispatch',
            path: {
                'id': id,
            },
            body: requestBody,
            mediaType: 'application/json',
            errors: {
                401: `Missing, invalid, expired, or revoked access token.`,
                403: `Authenticated principal is not authorized for this operation or resource.`,
            },
        });
    }
    /**
     * @returns Error Error
     * @returns Dispatch Success
     * @throws ApiError
     */
    public beginDispatch({
        id,
    }: {
        id: string,
    }): CancelablePromise<Error | Dispatch> {
        return this.httpRequest.request({
            method: 'POST',
            url: '/api/v1/tickets/{id}/dispatches',
            path: {
                'id': id,
            },
            errors: {
                400: `Invalid request`,
                401: `Missing, invalid, expired, or revoked access token.`,
                403: `Authenticated principal is not authorized for this operation or resource.`,
                404: `Resource not found`,
                409: `Operation conflicts with the current state`,
                500: `Internal server error`,
            },
        });
    }
    /**
     * @returns Error Error
     * @throws ApiError
     */
    public updateDispatch({
        id,
        dispatch,
        requestBody,
    }: {
        id: string,
        dispatch: string,
        requestBody: UpdateDispatch,
    }): CancelablePromise<Error> {
        return this.httpRequest.request({
            method: 'POST',
            url: '/api/v1/tickets/{id}/dispatches/{dispatch}',
            path: {
                'id': id,
                'dispatch': dispatch,
            },
            body: requestBody,
            mediaType: 'application/json',
            errors: {
                400: `Invalid request`,
                401: `Missing, invalid, expired, or revoked access token.`,
                403: `Authenticated principal is not authorized for this operation or resource.`,
                404: `Resource not found`,
                409: `Operation conflicts with the current state`,
                500: `Internal server error`,
            },
        });
    }
    /**
     * @returns Ticket Success
     * @returns Error Error
     * @throws ApiError
     */
    public transitionTicket({
        id,
        requestBody,
    }: {
        id: string,
        requestBody: TransitionTicket,
    }): CancelablePromise<Ticket | Error> {
        return this.httpRequest.request({
            method: 'POST',
            url: '/api/v1/tickets/{id}/transitions',
            path: {
                'id': id,
            },
            body: requestBody,
            mediaType: 'application/json',
            errors: {
                400: `Invalid request`,
                401: `Missing, invalid, expired, or revoked access token.`,
                403: `Authenticated principal is not authorized for this operation or resource.`,
                404: `Resource not found`,
                409: `Operation conflicts with the current state`,
                422: `Verification failed or requires human approval`,
                500: `Internal server error`,
            },
        });
    }
    /**
     * Every transition attempt recorded for the ticket, oldest first, with command check results and the gates each attempt opened.
     * @returns VerificationList Success
     * @returns Error Error
     * @throws ApiError
     */
    public listVerifications({
        id,
    }: {
        id: string,
    }): CancelablePromise<VerificationList | Error> {
        return this.httpRequest.request({
            method: 'GET',
            url: '/api/v1/tickets/{id}/verifications',
            path: {
                'id': id,
            },
            errors: {
                400: `Invalid request`,
                401: `Missing, invalid, expired, or revoked access token.`,
                403: `Authenticated principal is not authorized for this operation or resource.`,
                404: `Resource not found`,
                500: `Internal server error`,
            },
        });
    }
    /**
     * Every review of the ticket, oldest first, with rounds, findings and threads.
     * @returns ReviewList Success
     * @returns Error Error
     * @throws ApiError
     */
    public listReviews({
        id,
    }: {
        id: string,
    }): CancelablePromise<ReviewList | Error> {
        return this.httpRequest.request({
            method: 'GET',
            url: '/api/v1/tickets/{id}/reviews',
            path: {
                'id': id,
            },
            errors: {
                400: `Invalid request`,
                401: `Missing, invalid, expired, or revoked access token.`,
                403: `Authenticated principal is not authorized for this operation or resource.`,
                404: `Resource not found`,
                409: `Operation conflicts with the current state`,
                500: `Internal server error`,
            },
        });
    }
    /**
     * One review with its rounds, findings and threads.
     * @returns Review Success
     * @returns Error Error
     * @throws ApiError
     */
    public getReview({
        id,
        review,
    }: {
        id: string,
        review: string,
    }): CancelablePromise<Review | Error> {
        return this.httpRequest.request({
            method: 'GET',
            url: '/api/v1/tickets/{id}/reviews/{review}',
            path: {
                'id': id,
                'review': review,
            },
            errors: {
                400: `Invalid request`,
                401: `Missing, invalid, expired, or revoked access token.`,
                403: `Authenticated principal is not authorized for this operation or resource.`,
                404: `Resource not found`,
                409: `Operation conflicts with the current state`,
                500: `Internal server error`,
            },
        });
    }
    /**
     * The reviewer adds a pending finding while the review is in its turn. Pending findings can be edited or deleted until submitReview opens them.
     * @returns Error Error
     * @returns Finding Success
     * @throws ApiError
     */
    public createFinding({
        id,
        review,
        requestBody,
    }: {
        id: string,
        review: string,
        requestBody: CreateFinding,
    }): CancelablePromise<Error | Finding> {
        return this.httpRequest.request({
            method: 'POST',
            url: '/api/v1/tickets/{id}/reviews/{review}/findings',
            path: {
                'id': id,
                'review': review,
            },
            body: requestBody,
            mediaType: 'application/json',
            errors: {
                400: `Invalid request`,
                401: `Missing, invalid, expired, or revoked access token.`,
                403: `Authenticated principal is not authorized for this operation or resource.`,
                404: `Resource not found`,
                409: `Operation conflicts with the current state`,
                500: `Internal server error`,
            },
        });
    }
    /**
     * The reviewer edits a pending finding.
     * @returns Finding Success
     * @returns Error Error
     * @throws ApiError
     */
    public updateFinding({
        id,
        review,
        finding,
        requestBody,
    }: {
        id: string,
        review: string,
        /**
         * Finding number, displayed as F1, F2 and so on.
         */
        finding: number,
        requestBody: UpdateFinding,
    }): CancelablePromise<Finding | Error> {
        return this.httpRequest.request({
            method: 'PATCH',
            url: '/api/v1/tickets/{id}/reviews/{review}/findings/{finding}',
            path: {
                'id': id,
                'review': review,
                'finding': finding,
            },
            body: requestBody,
            mediaType: 'application/json',
            errors: {
                400: `Invalid request`,
                401: `Missing, invalid, expired, or revoked access token.`,
                403: `Authenticated principal is not authorized for this operation or resource.`,
                404: `Resource not found`,
                409: `Operation conflicts with the current state`,
                500: `Internal server error`,
            },
        });
    }
    /**
     * The reviewer deletes a pending finding.
     * @returns Error Error
     * @throws ApiError
     */
    public deleteFinding({
        id,
        review,
        finding,
    }: {
        id: string,
        review: string,
        /**
         * Finding number, displayed as F1, F2 and so on.
         */
        finding: number,
    }): CancelablePromise<Error> {
        return this.httpRequest.request({
            method: 'DELETE',
            url: '/api/v1/tickets/{id}/reviews/{review}/findings/{finding}',
            path: {
                'id': id,
                'review': review,
                'finding': finding,
            },
            errors: {
                400: `Invalid request`,
                401: `Missing, invalid, expired, or revoked access token.`,
                403: `Authenticated principal is not authorized for this operation or resource.`,
                404: `Resource not found`,
                409: `Operation conflicts with the current state`,
                500: `Internal server error`,
            },
        });
    }
    /**
     * The stage agent answers a finding with fixed, disputed or comment. The reviewer answers with resolved, reopened or comment.
     * @returns Finding Success
     * @returns Error Error
     * @throws ApiError
     */
    public replyToFinding({
        id,
        review,
        finding,
        requestBody,
    }: {
        id: string,
        review: string,
        /**
         * Finding number, displayed as F1, F2 and so on.
         */
        finding: number,
        requestBody: ReplyToFinding,
    }): CancelablePromise<Finding | Error> {
        return this.httpRequest.request({
            method: 'POST',
            url: '/api/v1/tickets/{id}/reviews/{review}/findings/{finding}/replies',
            path: {
                'id': id,
                'review': review,
                'finding': finding,
            },
            body: requestBody,
            mediaType: 'application/json',
            errors: {
                400: `Invalid request`,
                401: `Missing, invalid, expired, or revoked access token.`,
                403: `Authenticated principal is not authorized for this operation or resource.`,
                404: `Resource not found`,
                409: `Operation conflicts with the current state`,
                500: `Internal server error`,
            },
        });
    }
    /**
     * An admin dismisses or upholds an escalated finding. The last decision approves the review or grants one more round.
     * @returns Review Success
     * @returns Error Error
     * @throws ApiError
     */
    public decideFinding({
        id,
        review,
        finding,
        requestBody,
    }: {
        id: string,
        review: string,
        /**
         * Finding number, displayed as F1, F2 and so on.
         */
        finding: number,
        requestBody: DecideFinding,
    }): CancelablePromise<Review | Error> {
        return this.httpRequest.request({
            method: 'POST',
            url: '/api/v1/tickets/{id}/reviews/{review}/findings/{finding}/decision',
            path: {
                'id': id,
                'review': review,
                'finding': finding,
            },
            body: requestBody,
            mediaType: 'application/json',
            errors: {
                400: `Invalid request`,
                401: `Missing, invalid, expired, or revoked access token.`,
                403: `Authenticated principal is not authorized for this operation or resource.`,
                404: `Resource not found`,
                409: `Operation conflicts with the current state`,
                500: `Internal server error`,
            },
        });
    }
    /**
     * The reviewer ends its round. AWF derives the verdict as approved, changes requested or escalated.
     * @returns Review Success
     * @returns Error Error
     * @throws ApiError
     */
    public submitReview({
        id,
        review,
        requestBody,
    }: {
        id: string,
        review: string,
        requestBody: SubmitReview,
    }): CancelablePromise<Review | Error> {
        return this.httpRequest.request({
            method: 'POST',
            url: '/api/v1/tickets/{id}/reviews/{review}/submit',
            path: {
                'id': id,
                'review': review,
            },
            body: requestBody,
            mediaType: 'application/json',
            errors: {
                400: `Invalid request`,
                401: `Missing, invalid, expired, or revoked access token.`,
                403: `Authenticated principal is not authorized for this operation or resource.`,
                404: `Resource not found`,
                409: `Operation conflicts with the current state`,
                500: `Internal server error`,
            },
        });
    }
    /**
     * Every pull request watch of the ticket, oldest first. A watch records the PR a pull request stage looks after.
     * @returns PullRequestList Success
     * @returns Error Error
     * @throws ApiError
     */
    public listPullRequests({
        id,
    }: {
        id: string,
    }): CancelablePromise<PullRequestList | Error> {
        return this.httpRequest.request({
            method: 'GET',
            url: '/api/v1/tickets/{id}/pull-requests',
            path: {
                'id': id,
            },
            errors: {
                400: `Invalid request`,
                401: `Missing, invalid, expired, or revoked access token.`,
                403: `Authenticated principal is not authorized for this operation or resource.`,
                404: `Resource not found`,
                409: `Operation conflicts with the current state`,
                500: `Internal server error`,
            },
        });
    }
    /**
     * One pull request watch with its latest observation, checks, rounds and items.
     * @returns PullRequest Success
     * @returns Error Error
     * @throws ApiError
     */
    public getPullRequest({
        id,
        pr,
    }: {
        id: string,
        /**
         * Pull request watch ID.
         */
        pr: string,
    }): CancelablePromise<PullRequest | Error> {
        return this.httpRequest.request({
            method: 'GET',
            url: '/api/v1/tickets/{id}/pull-requests/{pr}',
            path: {
                'id': id,
                'pr': pr,
            },
            errors: {
                400: `Invalid request`,
                401: `Missing, invalid, expired, or revoked access token.`,
                403: `Authenticated principal is not authorized for this operation or resource.`,
                404: `Resource not found`,
                409: `Operation conflicts with the current state`,
                500: `Internal server error`,
            },
        });
    }
    /**
     * The stage agent stops the loop during a round and asks an admin for help.
     * @returns PullRequestSummary Success
     * @returns Error Error
     * @throws ApiError
     */
    public escalatePullRequest({
        id,
        pr,
        requestBody,
    }: {
        id: string,
        /**
         * Pull request watch ID.
         */
        pr: string,
        requestBody: EscalatePullRequest,
    }): CancelablePromise<PullRequestSummary | Error> {
        return this.httpRequest.request({
            method: 'POST',
            url: '/api/v1/tickets/{id}/pull-requests/{pr}/escalate',
            path: {
                'id': id,
                'pr': pr,
            },
            body: requestBody,
            mediaType: 'application/json',
            errors: {
                400: `Invalid request`,
                401: `Missing, invalid, expired, or revoked access token.`,
                403: `Authenticated principal is not authorized for this operation or resource.`,
                404: `Resource not found`,
                409: `Operation conflicts with the current state`,
                500: `Internal server error`,
            },
        });
    }
    /**
     * An admin continues an escalated watch, optionally granting extra rounds, or ends a watch whose PR was closed so that the stage agent can open a new PR.
     * @returns PullRequestSummary Success
     * @returns Error Error
     * @throws ApiError
     */
    public resumePullRequest({
        id,
        pr,
        requestBody,
    }: {
        id: string,
        /**
         * Pull request watch ID.
         */
        pr: string,
        requestBody: ResumePullRequest,
    }): CancelablePromise<PullRequestSummary | Error> {
        return this.httpRequest.request({
            method: 'POST',
            url: '/api/v1/tickets/{id}/pull-requests/{pr}/resume',
            path: {
                'id': id,
                'pr': pr,
            },
            body: requestBody,
            mediaType: 'application/json',
            errors: {
                400: `Invalid request`,
                401: `Missing, invalid, expired, or revoked access token.`,
                403: `Authenticated principal is not authorized for this operation or resource.`,
                404: `Resource not found`,
                409: `Operation conflicts with the current state`,
                500: `Internal server error`,
            },
        });
    }
    /**
     * @returns ApplyResult Success
     * @returns Error Error
     * @throws ApiError
     */
    public applyProject({
        requestBody,
    }: {
        requestBody: Config,
    }): CancelablePromise<ApplyResult | Error> {
        return this.httpRequest.request({
            method: 'PUT',
            url: '/api/v1/projects',
            body: requestBody,
            mediaType: 'application/json',
            errors: {
                400: `Invalid request`,
                401: `Missing, invalid, expired, or revoked access token.`,
                403: `Authenticated principal is not authorized for this operation or resource.`,
                409: `Operation conflicts with the current state`,
                500: `Internal server error`,
            },
        });
    }
    /**
     * @returns Config Success
     * @returns Error Error
     * @throws ApiError
     */
    public getProject({
        project,
    }: {
        project: string,
    }): CancelablePromise<Config | Error> {
        return this.httpRequest.request({
            method: 'GET',
            url: '/api/v1/projects/{project}',
            path: {
                'project': project,
            },
            errors: {
                400: `Invalid request`,
                401: `Missing, invalid, expired, or revoked access token.`,
                403: `Authenticated principal is not authorized for this operation or resource.`,
                404: `Resource not found`,
                500: `Internal server error`,
            },
        });
    }
    /**
     * @returns AttachmentList Success
     * @returns Error Error
     * @throws ApiError
     */
    public listAttachments({
        id,
    }: {
        id: string,
    }): CancelablePromise<AttachmentList | Error> {
        return this.httpRequest.request({
            method: 'GET',
            url: '/api/v1/tickets/{id}/attachments',
            path: {
                'id': id,
            },
            errors: {
                400: `Invalid request`,
                401: `Missing, invalid, expired, or revoked access token.`,
                403: `Authenticated principal is not authorized for this operation or resource.`,
                404: `Resource not found`,
                500: `Internal server error`,
            },
        });
    }
    /**
     * @returns Error Error
     * @returns Attachment Success
     * @throws ApiError
     */
    public uploadAttachment({
        id,
        filename,
        commit,
        requestBody,
    }: {
        id: string,
        /**
         * Filename to associate with the uploaded bytes.
         */
        filename: string,
        /**
         * Commit associated with the attachment.
         */
        commit?: string,
        /**
         * Raw attachment bytes with their original Content-Type.
         */
        requestBody?: Blob,
    }): CancelablePromise<Error | Attachment> {
        return this.httpRequest.request({
            method: 'POST',
            url: '/api/v1/tickets/{id}/attachments',
            path: {
                'id': id,
            },
            query: {
                'filename': filename,
                'commit': commit,
            },
            body: requestBody,
            mediaType: '*/*',
            errors: {
                400: `Invalid request`,
                401: `Missing, invalid, expired, or revoked access token.`,
                403: `Authenticated principal is not authorized for this operation or resource.`,
                404: `Resource not found`,
                413: `Attachment exceeds size limit`,
                500: `Internal server error`,
            },
        });
    }
    /**
     * @returns binary Success
     * @returns Error Error
     * @throws ApiError
     */
    public getAttachment({
        id,
        attachment,
    }: {
        id: string,
        attachment: string,
    }): CancelablePromise<Blob | Error> {
        return this.httpRequest.request({
            method: 'GET',
            url: '/api/v1/tickets/{id}/attachments/{attachment}',
            path: {
                'id': id,
                'attachment': attachment,
            },
            errors: {
                400: `Invalid request`,
                401: `Missing, invalid, expired, or revoked access token.`,
                403: `Authenticated principal is not authorized for this operation or resource.`,
                404: `Resource not found`,
                500: `Internal server error`,
            },
        });
    }
    /**
     * @returns Error Error
     * @throws ApiError
     */
    public deleteAttachment({
        id,
        attachment,
    }: {
        id: string,
        attachment: string,
    }): CancelablePromise<Error> {
        return this.httpRequest.request({
            method: 'DELETE',
            url: '/api/v1/tickets/{id}/attachments/{attachment}',
            path: {
                'id': id,
                'attachment': attachment,
            },
            errors: {
                400: `Invalid request`,
                401: `Missing, invalid, expired, or revoked access token.`,
                403: `Authenticated principal is not authorized for this operation or resource.`,
                404: `Resource not found`,
                500: `Internal server error`,
            },
        });
    }
}
