/**
 * Auto Generated and Deployed by the Declarative Lookup Rollup Summaries Tool package (dlrs),
 * adapted: Subscription__c needs an Account, so the generated testHandler call can't insert a blank record.
 **/
@IsTest
private class dlrs_Subscription_cTest {
    @IsTest
    private static void testTrigger() {
        Account a = new Account(Name = 'Test');
        insert a;
        insert new Subscription__c(Name = 'S', Account__c = a.Id, Status__c = 'Active', Amount__c = 100);
        System.assertEquals(100, [SELECT Active_Subscription_Total__c FROM Account WHERE Id = :a.Id].Active_Subscription_Total__c);
    }
}