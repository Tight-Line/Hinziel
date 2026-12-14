@IsTest
private class SubscriptionServiceTest {
    @IsTest
    static void defaultsStartDateToToday() {
        Account a = new Account(Name = 'Test');
        insert a;
        Subscription__c s = new Subscription__c(Name = 'S', Account__c = a.Id, Status__c = 'Active', Amount__c = 10);
        insert s;
        System.assertEquals(Date.today(), [SELECT Start_Date__c FROM Subscription__c WHERE Id = :s.Id].Start_Date__c);
        System.assertEquals(0, SubscriptionService.daysActive(s.Id));
    }

    @IsTest
    static void keepsExplicitStartDate() {
        Account a = new Account(Name = 'Test');
        insert a;
        Date start = Date.today().addDays(-10);
        Subscription__c s = new Subscription__c(Name = 'S', Account__c = a.Id, Status__c = 'Active', Amount__c = 10, Start_Date__c = start);
        insert s;
        System.assertEquals(10, SubscriptionService.daysActive(s.Id));
    }
}