import { LightningElement, api, wire } from 'lwc';
import daysActive from '@salesforce/apex/SubscriptionService.daysActive';

export default class SubscriptionAge extends LightningElement {
    @api recordId;

    @wire(daysActive, { subscriptionId: '$recordId' })
    days;
}